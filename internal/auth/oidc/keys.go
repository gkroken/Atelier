package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// keys is the provider's signing keys, fetched from its jwks_uri. Atelier keeps them
// itself, rather than through go-oidc's RemoteKeySet, so that failing to *get* the keys
// is told apart from a token that doesn't verify: go-oidc flattens both into one
// string (atelier-a1d2526-F1). Verification itself stays in go-oidc and go-jose; this
// only decides which public keys to hand them.
//
// Rotation (OIDC Core 10.1): a token no cached key verifies (a new kid, or a key
// rotated under the same kid or none) triggers a fetch, at most once per minRefresh,
// so a stream of forged tokens can't make Atelier hammer the provider. A failed fetch
// is retried at most every retryAfter.
type keys struct {
	url        string
	client     *http.Client
	retryAfter time.Duration
	now        func() time.Time

	mu       sync.Mutex
	set      []jose.JSONWebKey
	fetched  time.Time // last successful fetch
	lastFail time.Time
	lastErr  error
}

// minRefresh is the least time between two fetches triggered by tokens no cached key
// verifies.
const minRefresh = 10 * time.Second

// maxJWKS bounds a JWKS response; real ones are a few kilobytes.
const maxJWKS = 1 << 20

// supportedAlgs are the signature algorithms Atelier accepts on ID tokens, the
// asymmetric ones go-oidc supports. HS256 (keyed with the client secret) and none are
// never accepted.
var supportedAlgs = map[string]bool{
	"RS256": true, "RS384": true, "RS512": true,
	"ES256": true, "ES384": true, "ES512": true,
	"PS256": true, "PS384": true, "PS512": true,
	"EdDSA": true,
}

// verifying returns the published key that verifies the token's signature, or nil
// when none does, even after a fetch. It refetches when no cached key verifies: the
// kid is new, or the provider rotated a key without changing its kid (or uses none)
// (atelier-1c55d8c-F1). ErrUnavailable when the keys can't be fetched.
//
// Only the signature is checked here; the caller hands the key to go-oidc, which
// checks it again along with the claims.
func (k *keys) verifying(ctx context.Context, jws *jose.JSONWebSignature) (*jose.JSONWebKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	kid := jws.Signatures[0].Header.KeyID
	if key := k.match(jws, kid); key != nil {
		return key, nil
	}
	now := k.now()
	if !k.fetched.IsZero() && now.Sub(k.fetched) < minRefresh {
		return nil, nil // fetched just now and still no key verifies
	}
	if !k.lastFail.IsZero() && now.Sub(k.lastFail) < k.retryAfter {
		return nil, fmt.Errorf("%w: signing keys: fetch failed %s ago: %v", ErrUnavailable, now.Sub(k.lastFail).Round(time.Second), k.lastErr)
	}
	set, err := k.fetch(ctx)
	if err != nil {
		k.lastFail, k.lastErr = now, err
		return nil, fmt.Errorf("%w: signing keys from %s: %v", ErrUnavailable, k.url, err)
	}
	k.set, k.fetched, k.lastFail, k.lastErr = set, now, time.Time{}, nil
	return k.match(jws, kid), nil
}

// match is the cached key with this kid (any key, when the token names none) that
// verifies the signature.
func (k *keys) match(jws *jose.JSONWebSignature, kid string) *jose.JSONWebKey {
	for i := range k.set {
		key := &k.set[i]
		if kid != "" && key.KeyID != kid {
			continue
		}
		if _, err := jws.Verify(key); err == nil {
			return key
		}
	}
	return nil
}

// fetch gets the JWKS. Any failure to get a usable set (unreachable, a non-200
// answer, a body that isn't a JWKS, no signing keys in it) is the provider's.
func (k *keys) fetch(ctx context.Context) ([]jose.JSONWebKey, error) {
	// Like discovery: its own timeout, not the first caller's cancel.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKS+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxJWKS {
		return nil, fmt.Errorf("larger than %d bytes", maxJWKS)
	}
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("not a JWKS: %v", err)
	}
	var usable []jose.JSONWebKey
	for _, key := range set.Keys {
		if (key.Use == "" || key.Use == "sig") && key.IsPublic() && key.Valid() {
			usable = append(usable, key)
		}
	}
	if len(usable) == 0 {
		return nil, errors.New("no public signing keys in the JWKS")
	}
	return usable, nil
}
