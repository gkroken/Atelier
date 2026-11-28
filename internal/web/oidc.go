package web

// OpenID Connect sign-in on the main host (ADR-0005).
//
//	GET /signin/oidc?next=…     makes a Flow, keeps it in a sealed cookie, sends the
//	                            browser to the provider
//	GET /signin/oidc/callback   the provider sends the browser back with code and state
//
// The start is a link, not a form: a CSP form-action 'self' also governs where a form
// submission may redirect, so a POST couldn't go on to the provider. That's safe: the
// start only begins a flow in the browser that asks. What matters is the callback,
// which completes only with the flow cookie the same browser got at the start (state,
// RFC 9700 §2.1), so nobody can sign a victim in as themselves (login CSRF).
//
// Each flow has its own cookie, named after its state, so two tabs signing in at once
// (several IDE tabs after a sign-in ran out) don't undo each other. The cookie is
// sealed with AES-GCM under a key made at startup: the browser can't read the PKCE
// verifier or change any of it, and the server keeps nothing per flow, so starting
// flows costs it no memory. A restart forgets the key, and a flow in progress then
// asks the person to start again.
//
// After the provider: the username claim goes to the account lookup, like a typed user
// name, and only the OS's canonical name is kept; then PAM's account stage decides
// whether that account may sign in now (disabled, expired, locked, or an account SSSD
// doesn't serve), as it does for a password sign-in.

import (
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/auth/oidc"
	"github.com/gkroken/Atelier/internal/auth/pam"
)

// OIDC is a provider to sign in with; *oidc.Provider is one.
type OIDC interface {
	AuthURL(ctx context.Context, f oidc.Flow) (string, error)
	Exchange(ctx context.Context, code string, f oidc.Flow) (oidc.Identity, error)
}

const (
	oidcStartPath    = "/signin/oidc"
	oidcCallbackPath = "/signin/oidc/callback"
	// flowCookiePrefix + the start of the flow's state names its cookie.
	flowCookiePrefix = "__Host-atelier-oidc-"
	flowKeyLen       = 16
	// flowTTL is how long a person has at the provider, multi-factor included.
	flowTTL = 15 * time.Minute
	// maxFlows bounds the flows in progress in one browser, so starting many can't
	// pile cookies onto every request to the main host.
	maxFlows = 5
	// DefaultOIDCName is what the sign-in button calls the provider unless configured.
	DefaultOIDCName = "single sign-on"
)

// OIDCCallback is the redirect URI to register with the provider.
func OIDCCallback(mainHost string, https bool) string {
	scheme := "http://"
	if https {
		scheme = "https://"
	}
	return scheme + mainHost + oidcCallbackPath
}

// flow is what the flow cookie carries.
type flow struct {
	oidc.Flow
	Next    string `json:"x"`
	Expires int64  `json:"e"` // Unix seconds
}

func newSealer() cipher.AEAD {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

// seal returns the cookie value for fl, bound to the cookie's name.
func (f *Front) seal(name string, fl flow) string {
	plain, _ := json.Marshal(fl)
	nonce := make([]byte, f.sealer.NonceSize())
	_, _ = rand.Read(nonce)
	return base64.RawURLEncoding.EncodeToString(f.sealer.Seal(nonce, nonce, plain, []byte(name)))
}

// unseal opens a flow cookie; false if it was changed, sealed by another process, or
// is past its time.
func (f *Front) unseal(name, value string) (flow, bool) {
	var fl flow
	raw, err := base64.RawURLEncoding.DecodeString(value)
	n := f.sealer.NonceSize()
	if err != nil || len(raw) < n {
		return fl, false
	}
	plain, err := f.sealer.Open(nil, raw[:n], raw[n:], []byte(name))
	if err != nil || json.Unmarshal(plain, &fl) != nil {
		return fl, false
	}
	return fl, f.now().Unix() < fl.Expires
}

// flowCookieName is the cookie of the flow with this state. A state from a forged
// callback may make a name no browser sent, which then matches no cookie.
func flowCookieName(state string) (string, bool) {
	if len(state) < flowKeyLen {
		return "", false
	}
	return flowCookiePrefix + state[:flowKeyLen], true
}

// oidcStart is GET /signin/oidc.
func (f *Front) oidcStart(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	if f.o.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	if _, ok := f.signedIn(r); ok {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	fl := flow{Flow: oidc.NewFlow(), Next: next, Expires: f.now().Add(flowTTL).Unix()}
	ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)
	defer cancel()
	to, err := f.o.OIDC.AuthURL(ctx, fl.Flow)
	if err != nil {
		f.o.Logger.Error("OIDC sign-in could not reach the provider", "err", err)
		f.refused(r, "", "oidc", "unavailable")
		f.signinError(w, http.StatusServiceUnavailable, next, "Sign-in with "+f.oidcName()+" is unavailable right now. Try again in a minute.")
		return
	}
	f.dropOldFlows(w, r)
	name, _ := flowCookieName(fl.State)
	http.SetCookie(w, f.cookie(name, f.seal(name, fl), int(flowTTL/time.Second)))
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// dropOldFlows clears flow cookies that no longer open, and the oldest ones beyond
// maxFlows-1, to make room for a new one.
func (f *Front) dropOldFlows(w http.ResponseWriter, r *http.Request) {
	type live struct {
		name    string
		expires int64
	}
	var flows []live
	for _, c := range r.Cookies() {
		if !strings.HasPrefix(c.Name, flowCookiePrefix) {
			continue
		}
		if fl, ok := f.unseal(c.Name, c.Value); ok {
			flows = append(flows, live{c.Name, fl.Expires})
		} else {
			http.SetCookie(w, f.cookie(c.Name, "", -1))
		}
	}
	slices.SortFunc(flows, func(a, b live) int { return cmp.Compare(a.expires, b.expires) })
	for len(flows) > maxFlows-1 {
		http.SetCookie(w, f.cookie(flows[0].name, "", -1))
		flows = flows[1:]
	}
}

// oidcCallback is GET /signin/oidc/callback.
func (f *Front) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if f.o.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	state := q.Get("state")
	fl, ok := flow{}, false
	if name, valid := flowCookieName(state); valid {
		if c, err := r.Cookie(name); err == nil {
			http.SetCookie(w, f.cookie(name, "", -1)) // single use, whatever happens next
			fl, ok = f.unseal(name, c.Value)
			ok = ok && subtle.ConstantTimeCompare([]byte(fl.State), []byte(state)) == 1
		}
	}
	if !ok {
		// Back to an old callback after signing in: nothing to do.
		if _, in := f.signedIn(r); in {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		f.o.Logger.Info("OIDC callback refused: no matching sign-in in progress in this browser", "addr", clientAddr(r))
		f.refused(r, "", "oidc", "no_flow")
		f.signinError(w, http.StatusBadRequest, "/", "That sign-in took too long or was already used. Start again.")
		return
	}
	next := fl.Next
	if e := q.Get("error"); e != "" {
		f.o.Logger.Info("OIDC sign-in refused by the provider", "error", clip(e), "description", clip(q.Get("error_description")), "addr", clientAddr(r))
		f.refused(r, "", "oidc", "provider_refused")
		f.signinError(w, http.StatusForbidden, next, f.oidcName()+" didn't sign you in. Try again, or ask your administrator.")
		return
	}

	// Only now, with a real flow, does a request reach the provider and PAM.
	addrKey := "addr:" + clientAddr(r)
	if ok, _ := f.addrs.Try(addrKey); !ok {
		f.o.Logger.Warn("OIDC sign-in refused: too many attempts from this address", "addr", clientAddr(r))
		f.refused(r, "", "oidc", "rate_limited_address")
		f.signinError(w, http.StatusTooManyRequests, next, "Too many sign-in attempts from here. Wait a few minutes, then try again.")
		return
	}
	unavailable := func(what string, err error) {
		f.addrs.Refund(addrKey) // not the person's doing
		f.o.Logger.Error("OIDC sign-in: "+what, "err", err)
		f.refused(r, "", "oidc", "unavailable")
		f.signinError(w, http.StatusServiceUnavailable, next, "Sign-in is unavailable right now. Try again in a minute.")
	}

	ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)
	defer cancel()
	id, err := f.o.OIDC.Exchange(ctx, q.Get("code"), fl.Flow)
	switch {
	case err == nil:
	case errors.Is(err, oidc.ErrInvalid):
		f.o.Logger.Warn("OIDC sign-in refused", "addr", clientAddr(r), "why", err)
		f.refused(r, "", "oidc", "invalid_token")
		f.signinError(w, http.StatusForbidden, next, "Sign-in with "+f.oidcName()+" failed. Try again, or ask your administrator.")
		return
	default:
		unavailable("the provider could not complete it", err)
		return
	}

	acct, err := f.o.Accounts(id.Username)
	switch {
	case err == nil:
	case errors.Is(err, account.ErrNoAccount), errors.Is(err, account.ErrRefused):
		f.addrs.Refund(addrKey) // a real person the provider vouched for, not a guess
		f.o.Logger.Warn("OIDC sign-in: no usable account", "user", id.Username, "sub", id.Subject, "why", err)
		f.refused(r, id.Username, "oidc", "no_account")
		f.signinError(w, http.StatusForbidden, next, "You signed in as "+id.Username+", but that name has no account on this server. Ask your administrator.")
		return
	default:
		unavailable("could not look up the account", err)
		return
	}
	switch err := f.o.AccountCheck(ctx, acct.Name); {
	case err == nil:
	case errors.Is(err, pam.ErrAccount):
		f.addrs.Refund(addrKey)
		f.o.Logger.Warn("OIDC sign-in: account may not sign in", "user", acct.Name, "sub", id.Subject)
		f.refused(r, acct.Name, "oidc", "account_not_allowed")
		f.signinError(w, http.StatusForbidden, next, "The account "+acct.Name+" may not sign in here right now. Ask your administrator.")
		return
	default:
		unavailable("could not check the account", err)
		return
	}
	f.addrs.Refund(addrKey)
	f.startLogin(w, r, acct, "oidc")
	f.o.Logger.Info("signed in", "user", acct.Name, "method", "oidc", "sub", id.Subject, "addr", clientAddr(r))
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (f *Front) oidcName() string {
	if f.o.OIDCName != "" {
		return f.o.OIDCName
	}
	return DefaultOIDCName
}

func (f *Front) signinError(w http.ResponseWriter, status int, next, msg string) {
	f.render(w, status, signinPage, map[string]any{"Error": msg, "Next": next})
}

// clip bounds a value from the request before it is logged.
func clip(s string) string {
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return strings.ToValidUTF8(s, "?")
}
