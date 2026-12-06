// Package web is Atelier's HTTP front: sign-in and the home page on the main host,
// sessions on the sessions host (ADR-0016), and the checks every request passes first.
//
// Every request:
//   - must name one of the two configured hosts, or gets 421 before any routing
//     (against DNS rebinding, atelier-bfa99dc-F1);
//   - on the main host, a POST must come from the main host's own pages: Sec-Fetch-Site
//     "same-origin", or without it an Origin equal to the main origin. A sessions-host
//     page is same-site, not same-origin, so it can't post to the main host
//     (ADR-0016 amendment).
//
// Signing in: the password goes to the Checker (PAM), the name it returns to the
// account lookup, and only the OS's canonical name is kept (atelier-3b90b60-N3).
// Attempts are limited per typed name and per client address before the Checker is
// called; a failure always takes at least MinFailure, so the time taken doesn't tell
// an unknown name from a wrong password (atelier-7e6f55e-N1).
//
// OIDC sign-in is in oidc.go.
//
// Opening a session: the main host makes a single-use ticket and redirects to the
// sessions host, which swaps it for its own cookie. The cookies are host-only
// __Host- cookies, so neither host's reaches the other, and the proxy strips both
// before a request reaches an IDE.
package web

import (
	"context"
	"crypto/cipher"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/auth/pam"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/launcher"
	"github.com/gkroken/Atelier/internal/login"
	"github.com/gkroken/Atelier/internal/proxy"
	"github.com/gkroken/Atelier/internal/ratelimit"
	"github.com/gkroken/Atelier/internal/session"
)

// Cookie names. __Host-: Secure, Path=/, no Domain, so host-only (ADR-0016).
const (
	MainCookie     = "__Host-atelier"
	SessionsCookie = "__Host-atelier-s"
)

// enterPath is where the sessions host redeems a ticket. Outside /s/, so it never
// reaches an IDE.
const enterPath = "/_atelier/enter"

// Rate limits: per typed name, well under AD's usual lockout threshold; per client
// address, enough for a building behind one NAT address.
const (
	nameTries = 5
	addrTries = 30
	tryWindow = 15 * time.Minute
	// checkTimeout bounds one password check (an SSSD timeout is about 6 s).
	checkTimeout = 15 * time.Second
)

// DefaultMinFailure is how long a failed sign-in takes at least.
const DefaultMinFailure = time.Second

// Checker checks a password. pam.Checker and devauth.Checker are ones. Errors are
// pam's: ErrAuth, ErrAccount, ErrUnavailable, ErrBusy, or another failure.
type Checker interface {
	Check(ctx context.Context, user, password string) (string, error)
}

// Options configure the front.
type Options struct {
	MainHost, SessionsHost string // as in atelier.yaml, with a port unless 443 (or 80)
	HTTPS                  bool   // the URLs Atelier builds start https://
	Launcher               *launcher.Launcher
	Logins                 *login.Store
	Password               Checker // nil: no password sign-in
	Accounts               func(name string) (account.Account, error)
	// Settings is the loaded configuration the read-only admin pages show.
	Settings Settings
	// Activity, if set, is where the proxy records user activity for the idle timer
	// (the same one the launcher reads).
	Activity *proxy.Activity
	// OIDC, if set, offers sign-in with that provider, called OIDCName on the page
	// (default DefaultOIDCName). AccountCheck then decides whether an account the
	// provider signed in may sign in now: pam.Checker.Account, returning pam's errors.
	OIDC         OIDC
	OIDCName     string
	AccountCheck func(ctx context.Context, user string) error
	DevBanner    bool // say on every page that dev sign-in is on
	// IDEs and LookupIDE default to the ide registry (tests pass their own).
	IDEs       func() []string
	LookupIDE  func(name string) (ide.Definition, error)
	MinFailure time.Duration
	Logger     *slog.Logger
	// Audit records sign-ins, refused sign-ins and sign-outs. Default: nothing.
	Audit audit.Recorder
}

// Front is the HTTP handler.
type Front struct {
	o              Options
	mainOrigin     string
	sessionsOrigin string
	names, addrs   *ratelimit.Limiter
	proxy          http.Handler
	sleep          func(time.Duration)
	now            func() time.Time
	sealer         cipher.AEAD // OIDC flow cookies
}

// Identify is the launcher's way to learn who a sessions-host request is from: the
// sessions cookie's sign-in, or nobody.
func Identify(logins *login.Store) launcher.Identify {
	return func(r *http.Request) (string, bool) {
		c, err := r.Cookie(SessionsCookie)
		if err != nil {
			return "", false
		}
		l, ok := logins.Sessions(c.Value)
		if !ok {
			return "", false
		}
		return l.Account.Name, true
	}
}

// New returns the front.
func New(o Options) *Front {
	if o.MinFailure == 0 {
		o.MinFailure = DefaultMinFailure
	}
	if o.Audit == nil {
		o.Audit = audit.Nop{}
	}
	if o.OIDC != nil && o.AccountCheck == nil {
		panic("web: Options.OIDC needs Options.AccountCheck")
	}
	if o.IDEs == nil {
		o.IDEs, o.LookupIDE = ide.Names, ide.Lookup
	}
	scheme := "http://"
	if o.HTTPS {
		scheme = "https://"
	}
	return &Front{
		o:              o,
		mainOrigin:     scheme + o.MainHost,
		sessionsOrigin: scheme + o.SessionsHost,
		names:          ratelimit.New(nameTries, tryWindow),
		addrs:          ratelimit.New(addrTries, tryWindow),
		proxy:          proxy.New(o.Launcher, proxy.Options{Cookies: []string{MainCookie, SessionsCookie}, Logger: o.Logger, Activity: o.Activity}),
		sleep:          time.Sleep,
		now:            time.Now,
		sealer:         newSealer(),
	}
}

func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch strings.ToLower(r.Host) {
	case f.o.MainHost:
		f.main(w, r)
	case f.o.SessionsHost:
		f.sessions(w, r)
	default:
		f.unknownHost(w, r)
	}
}

// unknownHost answers a request for any other name (the server's address, a short
// name): a browser's GET or HEAD is sent to the same path on the main host, where
// sign-in and the host checks apply; anything else is refused (421), saying where
// Atelier is. Nothing is served under the other name, so DNS rebinding still gets
// nothing: the redirect only names mainHost, which any page could link to.
func (f *Front) unknownHost(w http.ResponseWriter, r *http.Request) {
	if r.Host != "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		// The path and query as parsed; a leading "//" stays a path on mainHost,
		// never another host.
		http.Redirect(w, r, f.mainOrigin+r.URL.RequestURI(), http.StatusFound)
		return
	}
	http.Error(w, "unknown host: Atelier is at "+f.mainOrigin+"/", http.StatusMisdirectedRequest)
}

// ---- main host ----

func (f *Front) main(w http.ResponseWriter, r *http.Request) {
	f.pageHeaders(w)
	if r.Method == http.MethodPost && !f.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	switch {
	case r.URL.Path == "/signin" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		if _, ok := f.signedIn(r); ok {
			http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
			return
		}
		f.render(w, http.StatusOK, signinPage, map[string]any{"Next": safeNext(r.URL.Query().Get("next"))})
	case r.URL.Path == "/signin" && r.Method == http.MethodPost:
		f.signIn(w, r)
	case r.URL.Path == oidcStartPath && r.Method == http.MethodGet:
		f.oidcStart(w, r)
	case r.URL.Path == oidcCallbackPath && r.Method == http.MethodGet:
		f.oidcCallback(w, r)
	case r.URL.Path == assetPath && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		// The dashboard's script: the same for everyone, nothing in it about anyone.
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "", assetTime, strings.NewReader(atelierJS))
	case r.URL.Path == "/signout" && r.Method == http.MethodPost:
		if l, ok := f.signedIn(r); ok {
			f.o.Logins.End(l)
			f.o.Logger.Info("signed out", "user", l.Account.Name)
			f.record(r, audit.SignOut, l.Account.Name)
		}
		http.SetCookie(w, f.cookie(MainCookie, "", -1))
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	default:
		l, ok := f.signedIn(r)
		if !ok {
			next := ""
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open/") {
				next = r.URL.RequestURI() // with ?to=, which safeNext checks
			}
			http.Redirect(w, r, "/signin"+query("next", safeNext(next)), http.StatusSeeOther)
			return
		}
		f.signedInRoutes(w, r, l)
	}
}

func (f *Front) signedInRoutes(w http.ResponseWriter, r *http.Request, l *login.Login) {
	acct := l.Account.Account
	switch {
	case r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		f.home(w, r, acct.Name)
	case r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/"):
		f.admin(w, r, acct.Name)
	case r.URL.Path == "/new" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		f.newSession(w, r, acct.Name)
	case (r.URL.Path == "/suspend" || r.URL.Path == "/quit" || r.URL.Path == "/rename") && r.Method == http.MethodGet:
		f.confirm(w, r, acct.Name, strings.TrimPrefix(r.URL.Path, "/"))
	case r.URL.Path == "/start" && r.Method == http.MethodPost:
		def, err := f.o.LookupIDE(r.FormValue("ide"))
		if err != nil {
			http.Error(w, "unknown IDE", http.StatusBadRequest)
			return
		}
		s, err := f.o.Launcher.StartWith(r.Context(), acct, def, launcher.StartOptions{
			Profile: r.FormValue("profile"), Name: r.FormValue("name"), Folder: r.FormValue("folder"),
			// One image field per IDE, so an image chosen for another IDE never comes along.
			Image: r.FormValue("image-" + def.Name),
		})
		if err != nil {
			f.actionFailed(w, r, "start", acct.Name, err)
			return
		}
		http.Redirect(w, r, "/open/"+s.ID, http.StatusSeeOther)
	case r.URL.Path == "/quit" && r.Method == http.MethodPost:
		if err := f.o.Launcher.Quit(r.Context(), acct.Name, r.FormValue("id")); err != nil {
			f.actionFailed(w, r, "quit", acct.Name, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case r.URL.Path == "/keep" && r.Method == http.MethodPost:
		if _, err := f.o.Launcher.SetKeepRunning(r.Context(), acct.Name, r.FormValue("id"), r.FormValue("on") == "1"); err != nil {
			f.actionFailed(w, r, "change", acct.Name, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case r.URL.Path == "/dismiss" && r.Method == http.MethodPost:
		// Only the user's own notice: the store matches on the account too.
		if err := f.o.Launcher.DismissNotice(r.Context(), acct.Name, r.FormValue("id")); err != nil {
			f.o.Logger.Error("dismiss notice", "user", acct.Name, "err", err)
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case r.URL.Path == "/rename" && r.Method == http.MethodPost:
		if err := f.o.Launcher.Rename(r.Context(), acct.Name, r.FormValue("id"), r.FormValue("name")); err != nil {
			f.actionFailed(w, r, "be renamed", acct.Name, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case r.URL.Path == "/suspend" && r.Method == http.MethodPost:
		if err := f.o.Launcher.Suspend(r.Context(), acct.Name, r.FormValue("id")); err != nil {
			f.actionFailed(w, r, "suspend", acct.Name, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case r.URL.Path == "/resume" && r.Method == http.MethodPost:
		id := r.FormValue("id")
		if _, err := f.o.Launcher.Resume(r.Context(), acct.Name, id); err != nil {
			f.actionFailed(w, r, "resume", acct.Name, err)
			return
		}
		// A deep link the suspended page carried lands where it pointed once resumed;
		// checked again here, since a form field is the client's to change.
		to, _ := sessionTo(r.FormValue("to"))
		http.Redirect(w, r, "/open/"+id+query("to", to), http.StatusSeeOther)
	case strings.HasPrefix(r.URL.Path, "/open/") && r.Method == http.MethodGet:
		id := strings.TrimPrefix(r.URL.Path, "/open/")
		s, ok := f.owned(acct.Name, id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if s.State == launcher.StateSuspended {
			// A GET changes nothing: the page asks for the resume (a POST), carrying a
			// checked deep link along.
			to, _ := sessionTo(r.URL.Query().Get("to"))
			f.render(w, http.StatusOK, suspendedPage, map[string]any{"ID": s.ID, "IDE": f.definition(s.IDE).Title, "To": to})
			return
		}
		// A deep link (?to=, from the sessions host or through sign-in) lands where it
		// pointed, inside this same session only; anything else the session's front page.
		dest := proxy.Prefix + id + "/"
		if to, ok := sessionTo(r.URL.Query().Get("to")); ok {
			dest += to
		}
		t := f.o.Logins.Ticket(l, dest)
		http.Redirect(w, r, f.sessionsOrigin+enterPath+query("ticket", t), http.StatusSeeOther)
	default:
		http.NotFound(w, r)
	}
}

// owned is user's session id, if they have one by that id.
func (f *Front) owned(user, id string) (launcher.Session, bool) {
	if !session.ValidID(id) {
		return launcher.Session{}, false
	}
	return f.o.Launcher.Get(user, id)
}

// actionFailed tells the user why a quit, suspend or resume didn't happen, in words
// they can act on. Someone else's session, or none, is "not found" either way.
func (f *Front) actionFailed(w http.ResponseWriter, r *http.Request, action, user string, err error) {
	status, msg := http.StatusInternalServerError, "The session could not "+action+". Try again, or ask your administrator."
	var atCap launcher.AtCapError
	switch {
	case errors.Is(err, launcher.ErrNotFound):
		status, msg = http.StatusNotFound, "There is no such session."
	case errors.Is(err, launcher.ErrBusy):
		status, msg = http.StatusConflict, "That session is busy with another action. Try again in a moment."
	case errors.As(err, &atCap):
		status, msg = http.StatusConflict, fmt.Sprintf("You're at your limit of %d running sessions. Suspend or quit one to start another.", atCap.Cap)
	case errors.Is(err, ide.ErrFolder):
		status, msg = http.StatusBadRequest, "That folder path can't be used. Give a folder inside your home folder, such as projects/thesis."
	case errors.Is(err, launcher.ErrNoFolder) && action == "start":
		status, msg = http.StatusBadRequest, "There's no such folder in your home folder, or you can't open it. Check the name, or leave it empty to start in your home folder."
	case errors.Is(err, launcher.ErrNoFolder):
		status, msg = http.StatusConflict, "This session's folder is gone from your home folder, or you can't open it, so it was left suspended. Put the folder back to resume it, or quit the session."
	case errors.Is(err, launcher.ErrName):
		status, msg = http.StatusBadRequest, fmt.Sprintf("That name can't be used. Use up to %d characters, on one line.", launcher.MaxNameLen)
	case errors.Is(err, launcher.ErrImage):
		status, msg = http.StatusConflict, "That image isn't available right now. Go back and choose another, or ask your administrator."
	case errors.Is(err, launcher.ErrProfile):
		status, msg = http.StatusBadRequest, "That session size isn't available to you. Go back and choose another."
	case errors.Is(err, launcher.ErrNotSaved):
		status, msg = http.StatusConflict, "The IDE could not save its state, so the session was left running and nothing was lost. Save your work in it, then try again."
	case errors.Is(err, launcher.ErrKeepNotOffered):
		status, msg = http.StatusConflict, "This session isn't suspended for being idle, so there is nothing to keep running."
	default:
		f.o.Logger.Error(action+" session", "user", user, "session", r.FormValue("id"), "err", err)
	}
	f.render(w, status, errorPage, map[string]any{"Message": msg, "Back": "/"})
}

// signIn is POST /signin.
func (f *Front) signIn(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	user := strings.TrimSpace(r.PostFormValue("user"))
	password := r.PostFormValue("password")
	next := safeNext(r.PostFormValue("next"))
	fail := func(status int, msg string) {
		if d := f.o.MinFailure - time.Since(start); d > 0 {
			f.sleep(d)
		}
		f.render(w, status, signinPage, map[string]any{"Error": msg, "User": user, "Next": next})
	}
	if f.o.Password == nil {
		fail(http.StatusForbidden, "Password sign-in is off.")
		return
	}
	if user == "" || password == "" {
		fail(http.StatusUnauthorized, "Enter your user name and password.")
		return
	}
	// The address first, so it bounds the account lookups too.
	addrKey := "addr:" + clientAddr(r)
	if ok, _ := f.addrs.Try(addrKey); !ok {
		f.o.Logger.Warn("sign-in refused: too many attempts from this address", "addr", clientAddr(r))
		f.refused(r, user, "password", "rate_limited_address")
		fail(http.StatusTooManyRequests, "Too many sign-in attempts from here. Wait a few minutes, then try again.")
		return
	}
	// Resolve the typed name to its account before any password check (no password is
	// needed for that). The name limit is keyed on the canonical name, so every
	// spelling SSSD maps to one AD account (alice, ALICE, alice@corp.example.com,
	// CORP\alice) shares one set of tries (atelier-d57d7bd-F1). A name without a usable
	// account never reaches PAM and gets the same answer as a wrong password
	// (atelier-d57d7bd-N1).
	pre, err := f.o.Accounts(user)
	switch {
	case err == nil:
	case errors.Is(err, account.ErrNoAccount), errors.Is(err, account.ErrRefused):
		f.o.Logger.Info("sign-in failed: no usable account", "user", user, "addr", clientAddr(r), "why", err)
		f.refused(r, user, "password", "no_account")
		fail(http.StatusUnauthorized, "Wrong user name or password.")
		return
	default: // NSS (SSSD) didn't answer
		f.addrs.Refund(addrKey)
		f.o.Logger.Error("sign-in could not look up the account", "user", user, "err", err)
		f.refused(r, user, "password", "unavailable")
		fail(http.StatusServiceUnavailable, "Sign-in is unavailable right now. Try again in a minute.")
		return
	}
	nameKey := "name:" + pre.Name
	if ok, _ := f.names.Try(nameKey); !ok {
		f.addrs.Refund(addrKey) // this attempt never reached a password check
		f.o.Logger.Warn("sign-in refused: too many attempts for this account", "user", pre.Name, "addr", clientAddr(r))
		f.refused(r, pre.Name, "password", "rate_limited_account")
		fail(http.StatusTooManyRequests, "Too many attempts for this user name. Wait a few minutes, then try again.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)
	defer cancel()
	pamUser, err := f.o.Password.Check(ctx, pre.Name, password)
	switch {
	case err == nil:
	case errors.Is(err, pam.ErrAuth), errors.Is(err, pam.ErrAccount):
		f.o.Logger.Info("sign-in failed", "user", pre.Name, "addr", clientAddr(r), "why", err)
		reason := "wrong_password"
		if errors.Is(err, pam.ErrAccount) {
			reason = "account_not_allowed"
		}
		f.refused(r, pre.Name, "password", reason)
		fail(http.StatusUnauthorized, "Wrong user name or password.")
		return
	default: // the directory is down, too busy, timed out, or misconfigured: not the user's doing
		f.names.Refund(nameKey)
		f.addrs.Refund(addrKey)
		f.o.Logger.Error("sign-in could not check the password", "user", pre.Name, "err", err)
		f.refused(r, pre.Name, "password", "unavailable")
		fail(http.StatusServiceUnavailable, "Sign-in is unavailable right now. Try again in a minute.")
		return
	}

	// PAM may hand back another name; it must still be the same account.
	acct, err := f.o.Accounts(pamUser)
	if err != nil || acct.Name != pre.Name {
		f.o.Logger.Error("sign-in: PAM's user isn't the account looked up", "typed", user, "account", pre.Name, "pam", pamUser, "err", err)
		f.refused(r, pre.Name, "password", "account_mismatch")
		fail(http.StatusUnauthorized, "Wrong user name or password.")
		return
	}
	f.names.Reset(nameKey)
	f.startLogin(w, r, acct, "password")
	f.o.Logger.Info("signed in", "user", acct.Name, "method", "password", "addr", clientAddr(r))
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// startLogin signs acct in on this browser. A sign-in already on it ends first, with
// its sessions-host cookie: on a shared computer the next person's sign-in never
// leaves the last person's sessions reachable.
func (f *Front) startLogin(w http.ResponseWriter, r *http.Request, acct account.Account, method string) {
	if old, ok := f.signedIn(r); ok {
		f.o.Logins.End(old)
		f.record(r, audit.SignOut, old.Account.Name, "reason", "replaced_by_new_sign_in")
	}
	token, _ := f.o.Logins.Create(acct, method)
	http.SetCookie(w, f.cookie(MainCookie, token, int(f.o.Logins.Max/time.Second)))
	f.record(r, audit.SignIn, acct.Name, "method", method)
}

// record writes an audit event caused by r: details are key, value pairs. Never a
// password, token or cookie.
func (f *Front) record(r *http.Request, kind, acct string, kv ...string) {
	var d map[string]string
	if len(kv) > 0 {
		d = make(map[string]string, len(kv)/2)
		for i := 0; i+1 < len(kv); i += 2 {
			d[kv[i]] = kv[i+1]
		}
	}
	f.o.Audit.Record(audit.Event{Kind: kind, Account: acct, Addr: clientAddr(r), Detail: d})
}

// refused records a refused sign-in: who it was for (as typed, or the account once
// known), how, and a short reason code.
func (f *Front) refused(r *http.Request, who, method, reason string) {
	f.record(r, audit.SignInRefused, who, "method", method, "reason", reason)
}

func (f *Front) signedIn(r *http.Request) (*login.Login, bool) {
	c, err := r.Cookie(MainCookie)
	if err != nil {
		return nil, false
	}
	return f.o.Logins.Main(c.Value)
}

// sameOrigin: the request comes from the main host's own pages.
func (f *Front) sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	return r.Header.Get("Origin") == f.mainOrigin
}

// ---- sessions host ----

func (f *Front) sessions(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == enterPath && r.Method == http.MethodGet:
		f.pageHeaders(w)
		token, to, ok := f.o.Logins.Redeem(r.URL.Query().Get("ticket"))
		if !ok {
			f.render(w, http.StatusForbidden, errorPage, map[string]any{
				"Message": "This link has expired.", "Back": f.mainOrigin + "/",
			})
			return
		}
		http.SetCookie(w, f.cookie(SessionsCookie, token, int(f.o.Logins.Max/time.Second)))
		http.Redirect(w, r, to, http.StatusSeeOther)
	case strings.HasPrefix(r.URL.Path, proxy.Prefix):
		// Not signed in on this host: a page load goes round the main host for a ticket
		// (sign-in first if needed). Anything else gets the proxy's 404.
		// A page load of one of your sessions that is suspended goes there too, to be
		// offered the resume. Only a navigation (or a client without fetch metadata)
		// is checked, not every script and image the IDE loads (atelier-b769894-N1).
		if r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") != "cors" {
			id, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, proxy.Prefix), "/")
			user, ok := Identify(f.o.Logins)(r)
			mode := r.Header.Get("Sec-Fetch-Mode")
			if session.ValidID(id) && (!ok || ((mode == "" || mode == "navigate") && f.suspended(user, id))) {
				// The rest of the link goes along, so the user lands where it pointed
				// (a Quarto preview at /s/<id>/proxy/3689/, say).
				rest := strings.TrimPrefix(strings.TrimPrefix(r.URL.EscapedPath(), proxy.Prefix+id), "/")
				if r.URL.RawQuery != "" {
					rest += "?" + r.URL.RawQuery
				}
				if _, ok := sessionTo(rest); !ok {
					rest = ""
				}
				http.Redirect(w, r, f.mainOrigin+"/open/"+id+query("to", rest), http.StatusSeeOther)
				return
			}
		}
		f.proxy.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

// suspended: user has a session id, and it is suspended.
func (f *Front) suspended(user, id string) bool {
	s, ok := f.owned(user, id)
	return ok && s.State == launcher.StateSuspended
}

// ---- helpers ----

func (f *Front) cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
}

// clientAddr is the peer's IP. Atelier is not behind a proxy (it terminates TLS), so
// no forwarded header is trusted.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// safeNext keeps a post-sign-in destination only if it is the home page or a
// session's /open/<id>, with a "to" that sessionTo accepts; anything else (another
// host, //evil, a script) becomes "/". It returns its own rebuilt form, never next.
func safeNext(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" || next == "" || next[0] != '/' || strings.HasPrefix(next, "//") {
		return "/"
	}
	id, ok := strings.CutPrefix(u.Path, "/open/")
	if !ok || !session.ValidID(id) || u.RawPath != "" {
		return "/"
	}
	to, _ := sessionTo(u.Query().Get("to"))
	return "/open/" + id + query("to", to)
}

// sessionTo checks to, the part of a link after /s/<id>/ (a path, and maybe a
// query), and returns it to be put after /s/<id>/: a relative path only, no scheme,
// host, "." or ".." segment (also encoded), backslash, control character or space,
// at most maxTo long. A fragment is dropped (browsers never send one). The caller
// prefixes it with the session's own path, so it can only ever point inside it.
func sessionTo(to string) (string, bool) {
	if to == "" || len(to) > maxTo || to[0] == '/' || strings.ContainsAny(to, "\\ ") {
		return "", false
	}
	for i := 0; i < len(to); i++ {
		if to[i] < 0x20 || to[i] == 0x7f {
			return "", false
		}
	}
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return "", false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." || strings.ContainsAny(seg, "\\") {
			return "", false
		}
	}
	out := u.EscapedPath()
	if strings.HasPrefix(out, "/") {
		return "", false
	}
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if out == "" {
		return "", false
	}
	return out, true
}

// maxTo is the longest deep link carried through /open.
const maxTo = 2048

func query(key, value string) string {
	if value == "" || (key == "next" && value == "/") {
		return ""
	}
	return "?" + url.Values{key: {value}}.Encode()
}

// pageHeaders are on every page Atelier itself serves.
//
// form-action names the sessions host too: browsers apply it to every redirect a form
// submission follows, and Start and Resume end on the sessions host's ticket redirect
// (atelier-25702dd-F1). Cross-Origin-Opener-Policy cuts the link between the dashboard
// and the IDE tab it opens, so a page in the IDE can't navigate the dashboard
// (atelier-25702dd-F2).
func (f *Front) pageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'unsafe-inline'; form-action 'self' "+f.sessionsOrigin+"; frame-ancestors 'none'; base-uri 'none'")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

func (f *Front) render(w http.ResponseWriter, status int, t *template.Template, data map[string]any) {
	data["Dev"] = f.o.DevBanner
	data["PasswordOn"] = f.o.Password != nil
	if f.o.OIDC != nil {
		data["OIDCName"] = f.oidcName()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := t.Execute(w, data); err != nil {
		f.o.Logger.Error("render page", "err", err)
	}
}
