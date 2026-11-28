package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"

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

// failJWKS fails every request for the JWKS at the connection, as an unreachable
// endpoint does; everything else goes through (the reviewer's probe for
// atelier-a1d2526-F1).
type failJWKS struct{ fail *bool }

func (f failJWKS) RoundTrip(r *http.Request) (*http.Response, error) {
	if *f.fail && strings.HasSuffix(r.URL.Path, "/jwks") {
		return nil, errors.New("simulated JWKS connection outage")
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Not getting the signing keys is the provider's trouble (ErrUnavailable), whatever
// the way it fails, and sign-in works again once the keys can be had
// (atelier-a1d2526-F1).
func TestKeysUnavailable(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		set  func(*oidctest.Provider)
	}{
		{"JWKS answers 503", func(p *oidctest.Provider) { p.JWKSStatus = http.StatusServiceUnavailable }},
		{"JWKS answers 404", func(p *oidctest.Provider) { p.JWKSStatus = http.StatusNotFound }},
		{"JWKS isn't JSON", func(p *oidctest.Provider) { p.JWKSBody = "<html>maintenance</html>" }},
		{"JWKS has no signing keys", func(p *oidctest.Provider) { p.JWKSBody = `{"keys":[]}` }},
		{"JWKS has only an encryption key", func(p *oidctest.Provider) {
			b, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.Key.PublicKey, KeyID: p.KeyID, Use: "enc"}}})
			if err != nil {
				panic(err)
			}
			p.JWKSBody = string(b)
		}},
		{"JWKS publishes a private key", func(p *oidctest.Provider) {
			b, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: p.Key, KeyID: p.KeyID, Use: "sig", Algorithm: "RS256"}}})
			if err != nil {
				panic(err)
			}
			p.JWKSBody = string(b)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp := oidctest.New(t)
			p := newProvider(t, idp)
			now := time.Unix(1_000_000, 0)
			p.now = func() time.Time { return now }
			idp.Set(tc.set)
			f := NewFlow()
			if _, err := p.Exchange(ctx, idp.Code(redirect, f.Nonce, f.Verifier), f); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("got %v, want ErrUnavailable", err)
			}
			// Within the retry interval: no new fetch, still unavailable.
			before := idp.JWKSFetches
			f = NewFlow()
			if _, err := p.Exchange(ctx, idp.Code(redirect, f.Nonce, f.Verifier), f); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("again: %v", err)
			}
			if idp.JWKSFetches != before {
				t.Errorf("fetched the JWKS again within the retry interval")
			}
			// The provider recovers; after the interval sign-in works.
			idp.Set(func(p *oidctest.Provider) { p.JWKSStatus, p.JWKSBody = 0, "" })
			now = now.Add(DefaultRetryAfter)
			if _, err := signIn(t, p, NewFlow()); err != nil {
				t.Fatalf("after recovery: %v", err)
			}
		})
	}

	t.Run("JWKS unreachable", func(t *testing.T) {
		idp := oidctest.New(t)
		fail := true
		p := New(Config{
			Issuer: idp.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
			RedirectURL: redirect, UsernameClaim: "preferred_username",
			HTTPClient: &http.Client{Transport: failJWKS{&fail}},
		})
		now := time.Unix(1_000_000, 0)
		p.now = func() time.Time { return now }
		f := NewFlow()
		if _, err := p.Exchange(ctx, idp.Code(redirect, f.Nonce, f.Verifier), f); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("got %v, want ErrUnavailable", err)
		}
		fail = false
		now = now.Add(DefaultRetryAfter)
		f = NewFlow()
		if _, err := p.Exchange(ctx, idp.Code(redirect, f.Nonce, f.Verifier), f); err != nil {
			t.Fatalf("after recovery: %v", err)
		}
	})
}

// A rotated key is fetched when a token first names it; the old one is no longer
// trusted once the provider stops publishing it.
func TestKeyRotation(t *testing.T) {
	idp := oidctest.New(t)
	p := newProvider(t, idp)
	now := time.Unix(1_000_000, 0)
	p.now = func() time.Time { return now }
	if _, err := signIn(t, p, NewFlow()); err != nil {
		t.Fatal(err)
	}
	if idp.JWKSFetches != 1 {
		t.Fatalf("%d JWKS fetches for the first sign-in", idp.JWKSFetches)
	}
	if _, err := signIn(t, p, NewFlow()); err != nil || idp.JWKSFetches != 1 {
		t.Fatalf("second sign-in: %v, %d fetches (want the cached key)", err, idp.JWKSFetches)
	}
	old := idp.Key
	idp.Rotate(t)
	now = now.Add(minRefresh)
	if _, err := signIn(t, p, NewFlow()); err != nil {
		t.Fatalf("after rotation: %v", err)
	}
	if idp.JWKSFetches != 2 {
		t.Errorf("%d JWKS fetches after rotation, want 2", idp.JWKSFetches)
	}
	// A token still signed with the retired key under its old kid: refused.
	idp.Set(func(q *oidctest.Provider) { q.SignWith, q.TokenKeyID = old, "k1" })
	now = now.Add(minRefresh)
	if _, err := signIn(t, p, NewFlow()); !errors.Is(err, ErrInvalid) {
		t.Errorf("retired key: %v, want ErrInvalid", err)
	}
}

// Tokens naming keys the provider doesn't publish are refused, and can't make
// Atelier fetch the JWKS more than once per minRefresh.
func TestForgedKeyIDs(t *testing.T) {
	idp := oidctest.New(t)
	p := newProvider(t, idp)
	now := time.Unix(1_000_000, 0)
	p.now = func() time.Time { return now }
	if _, err := signIn(t, p, NewFlow()); err != nil {
		t.Fatal(err)
	}
	idp.Set(func(q *oidctest.Provider) { q.TokenKeyID = "made-up" })
	for range 5 {
		if _, err := signIn(t, p, NewFlow()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("forged kid: %v, want ErrInvalid", err)
		}
	}
	if idp.JWKSFetches != 1 {
		t.Errorf("%d JWKS fetches for 5 forged kids within minRefresh, want 1", idp.JWKSFetches)
	}
	now = now.Add(minRefresh)
	if _, err := signIn(t, p, NewFlow()); !errors.Is(err, ErrInvalid) || idp.JWKSFetches != 2 {
		t.Errorf("after minRefresh: %v, %d fetches (want one more)", err, idp.JWKSFetches)
	}
}

// An ID token signed HS256 with the client secret (the algorithm-confusion attack) is
// refused: only the provider's asymmetric algorithms are accepted.
func TestHMACTokenRefused(t *testing.T) {
	idp := oidctest.New(t)
	idp.Set(func(q *oidctest.Provider) { q.HMAC = true })
	if _, err := signIn(t, newProvider(t, idp), NewFlow()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("HS256 token: %v, want ErrInvalid", err)
	}
}

// A provider that rotates its key under the same kid, or uses no kid at all, is
// followed: a token no cached key verifies triggers a fetch once minRefresh has
// passed (atelier-1c55d8c-F1, the reviewer's probe). Within minRefresh it is refused
// without a fetch, and a token signed with a key never published stays refused.
func TestRotationWithoutNewKeyID(t *testing.T) {
	for _, kid := range []string{"", "stable"} {
		t.Run("kid="+kid, func(t *testing.T) {
			idp := oidctest.New(t)
			idp.Set(func(q *oidctest.Provider) { q.KeyID = kid })
			p := newProvider(t, idp)
			now := time.Unix(1_000_000, 0)
			p.now = func() time.Time { return now }
			if _, err := signIn(t, p, NewFlow()); err != nil {
				t.Fatal(err)
			}
			idp.RotateKeepingKeyID(t)
			if _, err := signIn(t, p, NewFlow()); !errors.Is(err, ErrInvalid) || idp.JWKSFetches != 1 {
				t.Fatalf("within minRefresh: %v, %d fetches (want refused, no fetch)", err, idp.JWKSFetches)
			}
			now = now.Add(minRefresh)
			if _, err := signIn(t, p, NewFlow()); err != nil {
				t.Fatalf("after rotation: %v (fetches %d)", err, idp.JWKSFetches)
			}
			if idp.JWKSFetches != 2 {
				t.Errorf("%d fetches, want 2", idp.JWKSFetches)
			}
			// Deny control: a key never published, under the same kid, after minRefresh.
			other, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				t.Fatal(err)
			}
			idp.Set(func(q *oidctest.Provider) { q.SignWith = other })
			now = now.Add(minRefresh)
			if _, err := signIn(t, p, NewFlow()); !errors.Is(err, ErrInvalid) {
				t.Errorf("unpublished key: %v, want ErrInvalid", err)
			}
			if idp.JWKSFetches != 3 {
				t.Errorf("%d fetches, want 3 (one refresh for the failing signature)", idp.JWKSFetches)
			}
		})
	}
}
