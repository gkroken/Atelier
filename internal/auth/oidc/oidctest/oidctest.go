// Package oidctest is a fake OpenID Connect provider for tests: discovery, JWKS, an
// authorization endpoint that signs in whoever the test says, and a token endpoint
// that checks the client secret, the code, the redirect URI and the PKCE verifier like
// a real one. Tests can bend each ID token (claims, key, audience) to try refusals.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// Client credentials the fake accepts.
const (
	ClientID     = "atelier"
	ClientSecret = "test-secret"
)

// Provider is the fake. Set its fields before the flow they should affect.
type Provider struct {
	*httptest.Server
	Key *rsa.PrivateKey // the key in the JWKS

	mu sync.Mutex
	// User is who the authorization endpoint signs in: its claims go into the ID token
	// (sub defaults to "sub-" + preferred_username).
	User map[string]any
	// Tweak, if set, edits each ID token's claims just before signing.
	Tweak func(claims map[string]any)
	// SignWith, if set, signs ID tokens with another key (one not in the JWKS).
	SignWith *rsa.PrivateKey
	// TokenStatus, if set, makes the token endpoint answer with this status.
	TokenStatus int
	// DiscoveryDown makes discovery answer 503.
	DiscoveryDown bool
	// Discoveries counts discovery requests.
	Discoveries int
	// KeyID is the kid of Key in the JWKS and on ID tokens. Default "k1".
	KeyID string
	// TokenKeyID, if set, is the kid put on ID tokens instead of KeyID.
	TokenKeyID string
	// HMAC signs ID tokens HS256 with the client secret, the classic downgrade.
	HMAC bool
	// JWKSStatus, if set, makes the JWKS endpoint answer with this status;
	// JWKSBody, if set, is its body instead of the key set.
	JWKSStatus int
	JWKSBody   string
	// JWKSFetches counts JWKS requests.
	JWKSFetches int

	codes map[string]grant
}

type grant struct {
	redirect, challenge, nonce string
	user                       map[string]any
}

// New starts a fake provider; it stops when the test ends.
func New(t testing.TB) *Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{Key: key, KeyID: "k1", codes: map[string]grant{}, User: map[string]any{"preferred_username": "alice"}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

// Issuer is the fake's issuer URL.
func (p *Provider) Issuer() string { return p.URL }

// Set changes the fake's settings under its lock.
func (p *Provider) Set(f func(p *Provider)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *Provider) discovery(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.Discoveries++
	down := p.DiscoveryDown
	p.mu.Unlock()
	if down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, map[string]any{
		"issuer":                                p.URL,
		"authorization_endpoint":                p.URL + "/authorize",
		"token_endpoint":                        p.URL + "/token",
		"jwks_uri":                              p.URL + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

func (p *Provider) jwks(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.JWKSFetches++
	if p.JWKSStatus != 0 {
		http.Error(w, "jwks trouble", p.JWKSStatus)
		return
	}
	if p.JWKSBody != "" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(p.JWKSBody))
		return
	}
	writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.Key.PublicKey, KeyID: p.KeyID, Algorithm: "RS256", Use: "sig"}}})
}

// Rotate replaces the signing key with a new one under a new kid, as a provider's
// key rotation does; the JWKS then publishes only the new key.
func (p *Provider) Rotate(t testing.TB) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p.Set(func(p *Provider) { p.Key, p.KeyID = key, p.KeyID+"-next" })
}

// RotateKeepingKeyID replaces the signing key but publishes it under the same kid (or
// none, if KeyID is empty), as some providers do.
func (p *Provider) RotateKeepingKeyID(t testing.TB) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p.Set(func(p *Provider) { p.Key = key })
}

// authorize signs in p.User at once and redirects back with a code, as a provider
// does for someone already signed in to it.
func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	code := rand.Text()
	p.mu.Lock()
	user := map[string]any{}
	for k, v := range p.User {
		user[k] = v
	}
	p.codes[code] = grant{redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), user: user}
	p.mu.Unlock()
	u, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	back := u.Query()
	back.Set("code", code)
	back.Set("state", q.Get("state"))
	u.RawQuery = back.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// Code makes a code for the current p.User without a browser, as /authorize would for
// an authorization request with this redirect URI, nonce and PKCE verifier.
func (p *Provider) Code(redirect, nonce, verifier string) string {
	code := rand.Text()
	p.mu.Lock()
	defer p.mu.Unlock()
	user := map[string]any{}
	for k, v := range p.User {
		user[k] = v
	}
	p.codes[code] = grant{redirect: redirect, challenge: challenge(verifier), nonce: nonce, user: user}
	return code
}

func challenge(verifier string) string {
	s := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(s[:])
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.TokenStatus != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(p.TokenStatus)
		_, _ = w.Write([]byte(`{"error":"server_error"}`))
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	if id != ClientID || secret != ClientSecret {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	code := r.PostFormValue("code")
	g, ok := p.codes[code]
	delete(p.codes, code) // single use, as RFC 6749 requires
	if !ok || r.PostFormValue("grant_type") != "authorization_code" ||
		r.PostFormValue("redirect_uri") != g.redirect || challenge(r.PostFormValue("code_verifier")) != g.challenge {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	now := time.Now()
	claims := map[string]any{
		"iss": p.URL, "aud": ClientID, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	if g.nonce != "" {
		claims["nonce"] = g.nonce
	}
	for k, v := range g.user {
		claims[k] = v
	}
	if _, ok := claims["sub"]; !ok {
		claims["sub"] = fmt.Sprint("sub-", g.user["preferred_username"])
	}
	if p.Tweak != nil {
		p.Tweak(claims)
	}
	var key any = p.Key
	if p.SignWith != nil {
		key = p.SignWith
	}
	kid := p.KeyID
	if p.TokenKeyID != "" {
		kid = p.TokenKeyID
	}
	alg := jose.RS256
	if p.HMAC {
		key, alg = []byte(ClientSecret+ClientSecret+ClientSecret), jose.HS256 // HS256 wants 32+ bytes
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, KeyID: kid}}, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	payload, _ := json.Marshal(claims)
	jws, err := signer.Sign(payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idToken, _ := jws.CompactSerialize()
	writeJSON(w, map[string]any{"access_token": rand.Text(), "token_type": "Bearer", "expires_in": 300, "id_token": idToken})
}

func oauthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"error":%q}`, code)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
