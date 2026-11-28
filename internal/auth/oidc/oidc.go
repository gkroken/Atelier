// Package oidc signs people in through an OpenID Connect provider (ADR-0005): the
// authorization code flow with PKCE, the ID token verified, and one claim (by default
// preferred_username) handed back for the host account lookup. What the claim names is
// not trusted beyond that: the caller resolves it through the OS and PAM's account
// check, as for a password sign-in.
//
// The flow, as the OAuth 2.0 Security BCP (RFC 9700) and OIDC Core ask:
//   - state, a nonce and a PKCE verifier (S256) are made per sign-in and kept by the
//     caller, bound to the browser (web keeps them in a sealed cookie);
//   - the code is exchanged at the token endpoint with the client secret and the
//     verifier;
//   - the ID token's signature (keys from the provider's JWKS, fetched again when a
//     token names a key not yet seen, as the provider rotates them), issuer, audience,
//     expiry and nonce are checked, and azp when the token names more than one
//     audience. Not getting the keys is ErrUnavailable, a token that doesn't verify
//     is ErrInvalid (keys.go).
//
// Discovery is lazy: Atelier starts, and password sign-in works, while the provider is
// down. A failed discovery is retried at most every RetryAfter, so a dead provider
// costs one request per interval, not one per click.
package oidc

import (
	"context"
	"crypto"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"
)

var (
	// ErrUnavailable: the provider couldn't be reached or answered with an error that
	// isn't about this sign-in (discovery failed, a 5xx, a timeout). Not the user's doing.
	ErrUnavailable = errors.New("oidc: provider unavailable")
	// ErrInvalid: this sign-in failed: the code was refused, the ID token didn't
	// verify, or the username claim is missing or unusable.
	ErrInvalid = errors.New("oidc: sign-in refused")
)

// Defaults.
const (
	DefaultRetryAfter = 15 * time.Second
	// requestTimeout bounds one call to the provider (discovery, token, JWKS).
	requestTimeout = 10 * time.Second
	// maxUsername is the longest username claim accepted. Host account names are far
	// shorter; this only stops a provider's oddity reaching the account lookup.
	maxUsername = 256
)

// Config is one provider.
type Config struct {
	Issuer       string // exactly as the provider's discovery document states it
	ClientID     string
	ClientSecret string
	RedirectURL  string // https://<main host>/signin/oidc/callback
	// UsernameClaim names the claim mapped to a host account, e.g. preferred_username.
	UsernameClaim string
	// HTTPClient talks to the provider. Default: one with a 10 s timeout.
	HTTPClient *http.Client
	// RetryAfter is the least time between two discovery attempts after one failed.
	RetryAfter time.Duration
}

// Provider is a configured provider. Safe for concurrent use.
type Provider struct {
	cfg Config
	now func() time.Time

	mu       sync.Mutex
	d        *discovered // nil until discovery succeeds
	lastFail time.Time
	lastErr  error
}

// discovered is what discovery found.
type discovered struct {
	p    *gooidc.Provider
	algs []string // ID token algorithms: the provider's, limited to supportedAlgs
	keys *keys
}

// New returns a Provider. It makes no network call.
func New(cfg Config) *Provider {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: requestTimeout}
	}
	if cfg.RetryAfter == 0 {
		cfg.RetryAfter = DefaultRetryAfter
	}
	return &Provider{cfg: cfg, now: time.Now}
}

// Flow is one sign-in's secrets. The caller keeps it, bound to the browser, between
// AuthURL and Exchange, and uses it once.
type Flow struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"` // PKCE code verifier
}

// NewFlow makes a Flow: 256 random bits each for state and nonce, and a PKCE
// verifier (oauth2.GenerateVerifier, also 256 bits).
func NewFlow() Flow {
	return Flow{State: random(), Nonce: random(), Verifier: oauth2.GenerateVerifier()}
}

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails (crypto/rand panics instead)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Identity is who the provider says signed in.
type Identity struct {
	Subject  string // the provider's stable ID for the person (sub)
	Username string // the configured claim: what the host account lookup gets
}

func (p *Provider) ctx(ctx context.Context) context.Context {
	return gooidc.ClientContext(ctx, p.cfg.HTTPClient)
}

// provider discovers the provider once, retrying a failure at most every RetryAfter.
func (p *Provider) provider(ctx context.Context) (*discovered, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.d != nil {
		return p.d, nil
	}
	if !p.lastFail.IsZero() && p.now().Sub(p.lastFail) < p.cfg.RetryAfter {
		return nil, fmt.Errorf("%w: discovery failed %s ago: %v", ErrUnavailable, p.now().Sub(p.lastFail).Round(time.Second), p.lastErr)
	}
	// Discovery runs under the lock, so a burst of clicks makes one request. Its own
	// timeout bounds it, not the first caller's context: one impatient browser
	// mustn't fail discovery for everyone.
	dctx, cancel := context.WithTimeout(p.ctx(context.WithoutCancel(ctx)), requestTimeout)
	defer cancel()
	d, err := p.discover(dctx)
	if err != nil {
		p.lastFail, p.lastErr = p.now(), err
		return nil, fmt.Errorf("%w: discovery at %s: %v", ErrUnavailable, p.cfg.Issuer, err)
	}
	p.d = d
	return d, nil
}

func (p *Provider) discover(ctx context.Context) (*discovered, error) {
	gp, err := gooidc.NewProvider(ctx, p.cfg.Issuer)
	if err != nil {
		return nil, err
	}
	var meta struct {
		JWKS string   `json:"jwks_uri"`
		Algs []string `json:"id_token_signing_alg_values_supported"`
	}
	if err := gp.Claims(&meta); err != nil {
		return nil, err
	}
	if meta.JWKS == "" {
		return nil, errors.New("no jwks_uri in the discovery document")
	}
	if len(meta.Algs) == 0 {
		meta.Algs = []string{"RS256"} // OIDC Discovery's default
	}
	var algs []string
	for _, a := range meta.Algs {
		if supportedAlgs[a] {
			algs = append(algs, a)
		}
	}
	if len(algs) == 0 {
		return nil, fmt.Errorf("none of the provider's ID token algorithms %v is supported", meta.Algs)
	}
	return &discovered{p: gp, algs: algs, keys: &keys{
		url: meta.JWKS, client: p.cfg.HTTPClient, retryAfter: p.cfg.RetryAfter, now: p.now,
	}}, nil
}

func (p *Provider) oauth2(d *discovered) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		RedirectURL:  p.cfg.RedirectURL,
		Endpoint:     d.p.Endpoint(),
		// profile carries preferred_username. Nothing else is asked for.
		Scopes: []string{gooidc.ScopeOpenID, "profile"},
	}
}

// AuthURL is where to send the browser to sign in.
func (p *Provider) AuthURL(ctx context.Context, f Flow) (string, error) {
	d, err := p.provider(ctx)
	if err != nil {
		return "", err
	}
	return p.oauth2(d).AuthCodeURL(f.State, gooidc.Nonce(f.Nonce), oauth2.S256ChallengeOption(f.Verifier)), nil
}

// Exchange trades the callback's code for a verified ID token and returns who signed
// in. The caller has already checked the callback's state against f.State.
func (p *Provider) Exchange(ctx context.Context, code string, f Flow) (Identity, error) {
	if code == "" {
		return Identity{}, fmt.Errorf("%w: no code", ErrInvalid)
	}
	d, err := p.provider(ctx)
	if err != nil {
		return Identity{}, err
	}
	ctx = p.ctx(ctx)
	tok, err := p.oauth2(d).Exchange(ctx, code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil && re.Response.StatusCode < 500 {
			// invalid_grant and friends: a reused, expired or forged code, or a
			// verifier that doesn't match.
			return Identity{}, fmt.Errorf("%w: token endpoint: %v", ErrInvalid, err)
		}
		return Identity{}, fmt.Errorf("%w: token endpoint: %v", ErrUnavailable, err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Identity{}, fmt.Errorf("%w: no id_token in the token response", ErrInvalid)
	}
	idt, err := p.verify(ctx, d, raw)
	if err != nil {
		return Identity{}, err
	}
	return p.identity(idt, f.Nonce)
}

// verify checks the ID token: first that the provider's keys can be had (ErrUnavailable
// if not), then everything else through go-oidc (ErrInvalid).
func (p *Provider) verify(ctx context.Context, d *discovered, raw string) (*gooidc.IDToken, error) {
	algs := make([]jose.SignatureAlgorithm, len(d.algs))
	for i, a := range d.algs {
		algs[i] = jose.SignatureAlgorithm(a)
	}
	jws, err := jose.ParseSigned(raw, algs)
	if err != nil || len(jws.Signatures) != 1 {
		return nil, fmt.Errorf("%w: id_token: not a JWS signed once with %v: %v", ErrInvalid, d.algs, err)
	}
	key, err := d.keys.verifying(ctx, jws)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, fmt.Errorf("%w: id_token: no key the provider publishes verifies it (kid %q)", ErrInvalid, jws.Signatures[0].Header.KeyID)
	}
	v := gooidc.NewVerifier(p.cfg.Issuer, &gooidc.StaticKeySet{PublicKeys: []crypto.PublicKey{key.Key}},
		&gooidc.Config{ClientID: p.cfg.ClientID, SupportedSigningAlgs: d.algs})
	idt, err := v.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: id_token: %v", ErrInvalid, err)
	}
	return idt, nil
}

// identity checks what go-oidc's Verify leaves to the caller (nonce, azp) and reads
// the username claim.
func (p *Provider) identity(idt *gooidc.IDToken, nonce string) (Identity, error) {
	if idt.Nonce == "" || idt.Nonce != nonce {
		return Identity{}, fmt.Errorf("%w: nonce doesn't match this sign-in", ErrInvalid)
	}
	var claims map[string]json.RawMessage
	if err := idt.Claims(&claims); err != nil {
		return Identity{}, fmt.Errorf("%w: claims: %v", ErrInvalid, err)
	}
	// OIDC Core 3.1.3.7: with several audiences, azp must be present; it must be this
	// client whenever it is present.
	var azp string
	if raw, ok := claims["azp"]; ok {
		if json.Unmarshal(raw, &azp) != nil || azp != p.cfg.ClientID {
			return Identity{}, fmt.Errorf("%w: azp isn't this client", ErrInvalid)
		}
	} else if len(idt.Audience) > 1 {
		return Identity{}, fmt.Errorf("%w: several audiences and no azp", ErrInvalid)
	}
	if idt.Subject == "" {
		return Identity{}, fmt.Errorf("%w: no sub", ErrInvalid)
	}
	name, err := username(claims[p.cfg.UsernameClaim])
	if err != nil {
		return Identity{}, fmt.Errorf("%w: claim %s: %v", ErrInvalid, p.cfg.UsernameClaim, err)
	}
	return Identity{Subject: idt.Subject, Username: name}, nil
}

// username accepts a JSON string of printable characters, at most maxUsername bytes,
// with no surrounding space. Anything else (absent, a number, a list, control
// characters) is refused rather than coerced.
func username(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("absent")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", errors.New("not a string")
	}
	switch {
	case s == "":
		return "", errors.New("empty")
	case len(s) > maxUsername:
		return "", fmt.Errorf("longer than %d bytes", maxUsername)
	case !utf8.ValidString(s):
		return "", errors.New("not UTF-8")
	case strings.TrimSpace(s) != s:
		return "", errors.New("surrounding space")
	case strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0:
		return "", errors.New("unprintable characters")
	}
	return s, nil
}

// Issuer is the configured issuer, for logs.
func (p *Provider) Issuer() string { return p.cfg.Issuer }
