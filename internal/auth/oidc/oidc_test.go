package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/auth/oidc/oidctest"
)

const redirect = "https://atelier.test/signin/oidc/callback"

func newProvider(t *testing.T, idp *oidctest.Provider) *Provider {
	t.Helper()
	return New(Config{
		Issuer: idp.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
		RedirectURL: redirect, UsernameClaim: "preferred_username",
	})
}

// signIn runs the whole flow the way a browser would: AuthURL, the provider's
// authorization endpoint, the code from its redirect, then Exchange.
func signIn(t *testing.T, p *Provider, f Flow) (Identity, error) {
	t.Helper()
	ctx := context.Background()
	u, err := p.AuthURL(ctx, f)
	if err != nil {
		return Identity{}, err
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize: %s", resp.Status)
	}
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Query().Get("state"); got != f.State {
		t.Fatalf("state came back as %q", got)
	}
	return p.Exchange(ctx, back.Query().Get("code"), f)
}

func TestSignIn(t *testing.T) {
	idp := oidctest.New(t)
	p := newProvider(t, idp)
	f := NewFlow()
	id, err := signIn(t, p, f)
	if err != nil {
		t.Fatal(err)
	}
	if id.Username != "alice" || id.Subject != "sub-alice" {
		t.Fatalf("identity %+v", id)
	}

	// The authorization URL carries state, nonce and an S256 challenge, never the
	// verifier itself.
	u, _ := p.AuthURL(context.Background(), f)
	q, _ := url.Parse(u)
	v := q.Query()
	if v.Get("state") != f.State || v.Get("nonce") != f.Nonce || v.Get("code_challenge_method") != "S256" ||
		v.Get("redirect_uri") != redirect || !strings.Contains(v.Get("scope"), "openid") {
		t.Errorf("auth URL %s", u)
	}
	if strings.Contains(u, f.Verifier) {
		t.Error("auth URL contains the PKCE verifier")
	}
}

func TestNewFlowIsRandom(t *testing.T) {
	a, b := NewFlow(), NewFlow()
	if a.State == b.State || a.Nonce == b.Nonce || a.Verifier == b.Verifier || len(a.State) < 43 || len(a.Verifier) < 43 {
		t.Fatalf("%+v %+v", a, b)
	}
}

// Every way a sign-in can be forged or broken is refused with ErrInvalid.
func TestRefused(t *testing.T) {
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		set  func(*oidctest.Provider)
	}{
		{"signed with a key not in the JWKS", func(p *oidctest.Provider) { p.SignWith = other }},
		{"another issuer", func(p *oidctest.Provider) { p.Tweak = func(c map[string]any) { c["iss"] = "https://evil.test" } }},
		{"another audience", func(p *oidctest.Provider) { p.Tweak = func(c map[string]any) { c["aud"] = "other-client" } }},
		{"expired", func(p *oidctest.Provider) {
			p.Tweak = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }
		}},
		{"no nonce", func(p *oidctest.Provider) { p.Tweak = func(c map[string]any) { delete(c, "nonce") } }},
		{"another nonce", func(p *oidctest.Provider) { p.Tweak = func(c map[string]any) { c["nonce"] = "replayed" } }},
		{"several audiences, no azp", func(p *oidctest.Provider) {
			p.Tweak = func(c map[string]any) { c["aud"] = []string{oidctest.ClientID, "other"} }
		}},
		{"azp of another client", func(p *oidctest.Provider) {
			p.Tweak = func(c map[string]any) { c["aud"] = []string{oidctest.ClientID, "other"}; c["azp"] = "other" }
		}},
		{"no sub", func(p *oidctest.Provider) { p.Tweak = func(c map[string]any) { delete(c, "sub") } }},
		{"no username claim", func(p *oidctest.Provider) { p.User = map[string]any{"sub": "x"} }},
		{"username a number", func(p *oidctest.Provider) { p.User = map[string]any{"preferred_username": 1000} }},
		{"username a list", func(p *oidctest.Provider) { p.User = map[string]any{"preferred_username": []string{"alice", "root"}} }},
		{"username empty", func(p *oidctest.Provider) { p.User = map[string]any{"preferred_username": ""} }},
		{"username with a newline", func(p *oidctest.Provider) { p.User = map[string]any{"preferred_username": "alice\nroot"} }},
		{"username with surrounding space", func(p *oidctest.Provider) { p.User = map[string]any{"preferred_username": " alice"} }},
		{"username too long", func(p *oidctest.Provider) {
			p.User = map[string]any{"preferred_username": strings.Repeat("a", 257)}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp := oidctest.New(t)
			idp.Set(tc.set)
			_, err := signIn(t, newProvider(t, idp), NewFlow())
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v, want ErrInvalid", err)
			}
		})
	}
}

// A matching azp with several audiences is fine (allow control for the azp cases).
func TestAzpAccepted(t *testing.T) {
	idp := oidctest.New(t)
	idp.Set(func(p *oidctest.Provider) {
		p.Tweak = func(c map[string]any) { c["aud"] = []string{oidctest.ClientID, "other"}; c["azp"] = oidctest.ClientID }
	})
	if _, err := signIn(t, newProvider(t, idp), NewFlow()); err != nil {
		t.Fatal(err)
	}
}

// The token endpoint's checks reach the caller as ErrInvalid: a wrong PKCE verifier,
// a reused code, an unknown code, a wrong client secret.
func TestTokenEndpointRefusals(t *testing.T) {
	ctx := context.Background()
	idp := oidctest.New(t)
	p := newProvider(t, idp)
	f := NewFlow()

	wrong := f
	wrong.Verifier = NewFlow().Verifier
	if _, err := p.Exchange(ctx, idp.Code(redirect, f.Nonce, f.Verifier), wrong); !errors.Is(err, ErrInvalid) {
		t.Errorf("wrong verifier: %v", err)
	}

	code := idp.Code(redirect, f.Nonce, f.Verifier)
	if _, err := p.Exchange(ctx, code, f); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if _, err := p.Exchange(ctx, code, f); !errors.Is(err, ErrInvalid) {
		t.Errorf("reused code: %v", err)
	}
	if _, err := p.Exchange(ctx, "made-up", f); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown code: %v", err)
	}
	if _, err := p.Exchange(ctx, "", f); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty code: %v", err)
	}

	bad := New(Config{Issuer: idp.Issuer(), ClientID: oidctest.ClientID, ClientSecret: "wrong",
		RedirectURL: redirect, UsernameClaim: "preferred_username"})
	if _, err := bad.Exchange(ctx, idp.Code(redirect, f.Nonce, f.Verifier), f); !errors.Is(err, ErrInvalid) {
		t.Errorf("wrong client secret: %v", err)
	}
}

// A provider that is down is ErrUnavailable, not the user's fault, and discovery is
// retried at most every RetryAfter.
func TestUnavailable(t *testing.T) {
	ctx := context.Background()
	idp := oidctest.New(t)
	idp.Set(func(p *oidctest.Provider) { p.DiscoveryDown = true })
	p := newProvider(t, idp)
	now := time.Unix(1_000_000, 0)
	p.now = func() time.Time { return now }

	for range 3 {
		if _, err := p.AuthURL(ctx, NewFlow()); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("down: %v", err)
		}
	}
	if idp.Discoveries != 1 {
		t.Errorf("%d discoveries in the retry interval, want 1", idp.Discoveries)
	}

	idp.Set(func(p *oidctest.Provider) { p.DiscoveryDown = false })
	now = now.Add(DefaultRetryAfter)
	if _, err := signIn(t, p, NewFlow()); err != nil {
		t.Fatalf("after the provider came back: %v", err)
	}

	// The token endpoint failing with a 5xx is the provider's trouble.
	idp.Set(func(p *oidctest.Provider) { p.TokenStatus = http.StatusBadGateway })
	f := NewFlow()
	if _, err := p.Exchange(ctx, idp.Code(redirect, f.Nonce, f.Verifier), f); !errors.Is(err, ErrUnavailable) {
		t.Errorf("token endpoint 502: %v", err)
	}

	// Nothing listening at all.
	gone := New(Config{Issuer: "http://127.0.0.1:1", ClientID: "x", ClientSecret: "y", RedirectURL: redirect, UsernameClaim: "preferred_username"})
	if _, err := gone.AuthURL(ctx, NewFlow()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nothing listening: %v", err)
	}
}

// A canceled request doesn't fail discovery for the requests after it.
func TestDiscoveryIgnoresCallerCancel(t *testing.T) {
	idp := oidctest.New(t)
	p := newProvider(t, idp)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.AuthURL(ctx, NewFlow()); err != nil {
		t.Fatalf("canceled caller: %v", err)
	}
}
