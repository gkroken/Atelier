package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/auth/oidc"
	"github.com/gkroken/Atelier/internal/auth/oidc/oidctest"
	"github.com/gkroken/Atelier/internal/auth/pam"
)

type oidcEnv struct {
	*env
	idp     *oidctest.Provider
	mu      sync.Mutex
	checked []string // names AccountCheck got
}

// newOIDCEnv is newEnv with sign-in through the fake provider too.
func newOIDCEnv(t *testing.T) *oidcEnv {
	t.Helper()
	e := &oidcEnv{env: newEnv(t), idp: oidctest.New(t)}
	e.front.o.OIDC = oidc.New(oidc.Config{
		Issuer: e.idp.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
		RedirectURL: OIDCCallback(mainHost, true), UsernameClaim: "preferred_username",
	})
	e.front.o.OIDCName = "Example ID"
	e.front.o.AccountCheck = func(_ context.Context, user string) error {
		e.mu.Lock()
		e.checked = append(e.checked, user)
		e.mu.Unlock()
		switch user {
		case "disabled":
			return pam.ErrAccount
		case "down":
			return pam.ErrUnavailable
		}
		return nil
	}
	return e
}

// as makes the provider sign in this username.
func (e *oidcEnv) as(username string) {
	e.idp.Set(func(p *oidctest.Provider) { p.User = map[string]any{"preferred_username": username} })
}

// oidcStart begins a flow and returns the provider's answer: the callback URL with
// code and state.
func (b *browser) oidcStart(idp *oidctest.Provider, next string) string {
	b.e.t.Helper()
	w := b.do("GET", mainOrigin+"/signin/oidc"+query("next", next), nil, nil)
	to := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(to, idp.URL+"/authorize?") {
		b.e.t.Fatalf("start: %d %q %s", w.Code, to, w.Body)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(to)
	if err != nil {
		b.e.t.Fatal(err)
	}
	resp.Body.Close()
	back := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(back, mainOrigin+"/signin/oidc/callback?") {
		b.e.t.Fatalf("provider: %d %q", resp.StatusCode, back)
	}
	return back
}

func (b *browser) oidcSignIn(idp *oidctest.Provider, next string) *http.Response {
	b.e.t.Helper()
	return b.do("GET", b.oidcStart(idp, next), nil, nil).Result()
}

func (b *browser) flowCookies() int {
	n := 0
	for name := range b.jar[mainHost] {
		if strings.HasPrefix(name, flowCookiePrefix) {
			n++
		}
	}
	return n
}

func TestOIDCSignIn(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	w := b.oidcSignIn(e.idp, "")
	if w.StatusCode != http.StatusSeeOther || w.Header.Get("Location") != "/" {
		t.Fatalf("callback: %d %q", w.StatusCode, w.Header.Get("Location"))
	}
	l, ok := e.front.o.Logins.Main(b.jar[mainHost][MainCookie])
	if !ok || l.Account.Name != "alice" || l.Method != "oidc" {
		t.Fatalf("login %+v %v", l, ok)
	}
	if n := b.flowCookies(); n != 0 {
		t.Errorf("%d flow cookies left after the callback", n)
	}
	if e.pam.calls != 0 {
		t.Errorf("the password checker was called %d times", e.pam.calls)
	}
	// The flow cookie is a host-only, Lax (the callback is a cross-site top-level GET),
	// short-lived one.
	start := b.do("GET", mainOrigin+"/signin/oidc", nil, nil) // signed in: straight on
	if start.Code != http.StatusSeeOther || start.Header().Get("Location") != "/" {
		t.Errorf("start while signed in: %d %q", start.Code, start.Header().Get("Location"))
	}
	fresh := e.browser()
	r := fresh.do("GET", mainOrigin+"/signin/oidc", nil, nil)
	c := r.Result().Cookies()[0]
	if !strings.HasPrefix(c.Name, flowCookiePrefix) || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" || c.MaxAge != int(flowTTL/time.Second) {
		t.Errorf("flow cookie %+v", c)
	}
	// The cookie doesn't show the PKCE verifier, nonce or state.
	loc, _ := url.Parse(r.Header().Get("Location"))
	for _, k := range []string{"state", "nonce"} {
		if v := loc.Query().Get(k); v == "" || strings.Contains(c.Value, v) {
			t.Errorf("%s %q readable in the cookie", k, v)
		}
	}
}

func TestOIDCCanonicalNameAndAccountCheck(t *testing.T) {
	e := newOIDCEnv(t)
	e.as("ALICE@corp.example.com")
	b := e.browser()
	if w := b.oidcSignIn(e.idp, ""); w.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback: %d", w.StatusCode)
	}
	if l, ok := e.front.o.Logins.Main(b.jar[mainHost][MainCookie]); !ok || l.Account.Name != "alice" {
		t.Fatalf("login %+v", l)
	}
	if len(e.checked) != 1 || e.checked[0] != "alice" {
		t.Errorf("account check got %q, want the canonical name", e.checked)
	}
}

func TestOIDCNextSurvivesTheProvider(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	b.do("POST", mainOrigin+"/signout", nil, nil)
	// A bookmark of the session goes round sign-in, and the page offers the provider.
	w := b.do("GET", mainOrigin+"/open/"+id, nil, nil)
	w = b.do("GET", mainOrigin+w.Header().Get("Location"), nil, nil)
	if !strings.Contains(w.Body.String(), `href="/signin/oidc?next=%2fopen%2f`+id+`"`) {
		t.Fatalf("sign-in page: %s", w.Body)
	}
	got := b.oidcSignIn(e.idp, "/open/"+id)
	if got.StatusCode != http.StatusSeeOther || got.Header.Get("Location") != "/open/"+id {
		t.Fatalf("callback: %d %q", got.StatusCode, got.Header.Get("Location"))
	}
	if w := b.open(id); w.Code != 200 || w.Body.String() != "IDE page" {
		t.Fatalf("open: %d %s", w.Code, w.Body)
	}
}

func TestOIDCRefusals(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(e *oidcEnv)
		status int
		msg    string
	}{
		{"no account", func(e *oidcEnv) { e.as("mallory") }, 403, "You signed in as mallory, but that name has no account on this server"},
		{"refused account", func(e *oidcEnv) { e.as("refused") }, 403, "has no account on this server"},
		{"account may not sign in", func(e *oidcEnv) { e.as("disabled") }, 403, "The account disabled may not sign in here right now"},
		{"account check unavailable", func(e *oidcEnv) { e.as("down") }, 503, "Sign-in is unavailable right now"},
		{"account lookup unavailable", func(e *oidcEnv) { e.as("nss-down") }, 503, "Sign-in is unavailable right now"},
		{"token refused", func(e *oidcEnv) { e.idp.Set(func(p *oidctest.Provider) { p.TokenStatus = 400 }) }, 403, "Sign-in with Example ID failed"},
		{"token endpoint down", func(e *oidcEnv) { e.idp.Set(func(p *oidctest.Provider) { p.TokenStatus = 502 }) }, 503, "Sign-in is unavailable right now"},
		{"bad ID token", func(e *oidcEnv) {
			e.idp.Set(func(p *oidctest.Provider) { p.Tweak = func(c map[string]any) { c["aud"] = "someone-else" } })
		}, 403, "failed"},
		{"username claim missing", func(e *oidcEnv) { e.idp.Set(func(p *oidctest.Provider) { p.User = map[string]any{"sub": "x"} }) }, 403, "failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newOIDCEnv(t)
			c.setup(e)
			b := e.browser()
			w := b.do("GET", b.oidcStart(e.idp, ""), nil, nil)
			if w.Code != c.status || !strings.Contains(w.Body.String(), c.msg) {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
			if b.jar[mainHost][MainCookie] != "" {
				t.Errorf("signed in anyway")
			}
			if n := b.flowCookies(); n != 0 {
				t.Errorf("%d flow cookies left", n)
			}
			// The page offers both ways to try again.
			if body := w.Body.String(); !strings.Contains(body, `href="/signin/oidc`) || !strings.Contains(body, `action="/signin"`) {
				t.Errorf("no way to try again: %s", body)
			}
		})
	}
}

func TestOIDCProviderSaysNo(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	back, _ := url.Parse(b.oidcStart(e.idp, ""))
	q := back.Query()
	q.Del("code")
	q.Set("error", "access_denied")
	back.RawQuery = q.Encode()
	w := b.do("GET", back.String(), nil, nil)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "Example ID didn&#39;t sign you in") || b.jar[mainHost][MainCookie] != "" {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

// The callback completes only in the browser that started the flow, once, with its
// state, before the flow runs out.
func TestOIDCCallbackNeedsItsFlow(t *testing.T) {
	cases := []struct {
		name string
		// do returns the browser that calls back, and the URL it calls.
		do func(e *oidcEnv, b *browser, back string) (*browser, string)
	}{
		{"another browser (login CSRF)", func(e *oidcEnv, b *browser, back string) (*browser, string) { return e.browser(), back }},
		{"state changed", func(e *oidcEnv, b *browser, back string) (*browser, string) {
			return b, withState(back, func(s string) string { return s[:flowKeyLen] + flip(s[flowKeyLen:]) })
		}},
		{"cookie changed", func(e *oidcEnv, b *browser, back string) (*browser, string) {
			for name, v := range b.jar[mainHost] {
				if strings.HasPrefix(name, flowCookiePrefix) {
					b.jar[mainHost][name] = v[:20] + flip(v[20:])
				}
			}
			return b, back
		}},
		{"cookie moved to another flow's name", func(e *oidcEnv, b *browser, back string) (*browser, string) {
			for name, v := range b.jar[mainHost] {
				if strings.HasPrefix(name, flowCookiePrefix) {
					delete(b.jar[mainHost], name)
					b.jar[mainHost][flowCookiePrefix+"AAAAAAAAAAAAAAAA"] = v
				}
			}
			return b, withState(back, func(s string) string { return "AAAAAAAAAAAAAAAA" + s[flowKeyLen:] })
		}},
		{"too late", func(e *oidcEnv, b *browser, back string) (*browser, string) {
			e.front.now = func() time.Time { return time.Now().Add(flowTTL + time.Second) }
			return b, back
		}},
		{"another process's cookie (restart)", func(e *oidcEnv, b *browser, back string) (*browser, string) {
			e.front.sealer = newSealer()
			return b, back
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newOIDCEnv(t)
			b := e.browser()
			caller, back := c.do(e, b, b.oidcStart(e.idp, ""))
			w := caller.do("GET", back, nil, nil)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "Start again") {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
			if caller.jar[mainHost][MainCookie] != "" || b.jar[mainHost][MainCookie] != "" {
				t.Errorf("signed in anyway")
			}
		})
	}
}

func TestOIDCCallbackIsSingleUse(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	back := b.oidcStart(e.idp, "")
	sealed := map[string]string{}
	for k, v := range b.jar[mainHost] {
		sealed[k] = v
	}
	if w := b.do("GET", back, nil, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("first: %d %s", w.Code, w.Body)
	}
	// Back to the callback while signed in: home, nothing else.
	if w := b.do("GET", back, nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("again while signed in: %d %q", w.Code, w.Header().Get("Location"))
	}
	// Someone who copied the flow cookie and the callback URL gets nothing: the code
	// is spent at the provider.
	thief := e.browser()
	thief.jar[mainHost] = sealed
	if w := thief.do("GET", back, nil, nil); w.Code != 403 || thief.jar[mainHost][MainCookie] != "" {
		t.Errorf("replay: %d %s", w.Code, w.Body)
	}
}

func TestOIDCTwoTabsAtOnce(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	first := b.oidcStart(e.idp, "")
	second := b.oidcStart(e.idp, "")
	if n := b.flowCookies(); n != 2 {
		t.Fatalf("%d flow cookies, want one per flow", n)
	}
	if w := b.do("GET", second, nil, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("second: %d %s", w.Code, w.Body)
	}
	if w := b.do("GET", first, nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("first: %d %s", w.Code, w.Body)
	}
	if n := b.flowCookies(); n != 0 {
		t.Errorf("%d flow cookies left", n)
	}
}

func TestOIDCProviderDownAtStart(t *testing.T) {
	e := newOIDCEnv(t)
	e.idp.Set(func(p *oidctest.Provider) { p.DiscoveryDown = true })
	b := e.browser()
	w := b.do("GET", mainOrigin+"/signin/oidc", nil, nil)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "Sign-in with Example ID is unavailable") || b.flowCookies() != 0 {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	// Password sign-in still works.
	if w := b.signIn("alice", "pw-a"); w.Code != http.StatusSeeOther {
		t.Errorf("password sign-in: %d", w.Code)
	}
}

// A new sign-in on a browser ends the one before it, sessions host included.
func TestNewSignInEndsTheLastOne(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	// Bob's flow started in another tab before alice signed in (a signed-in browser
	// starting one goes straight home).
	e.as("bob")
	bobBack := b.oidcStart(e.idp, "")
	b.signIn("alice", "pw-a")
	id := e.start(b)
	if w := b.open(id); w.Code != 200 {
		t.Fatalf("open: %d", w.Code)
	}
	oldMain, oldSess := b.jar[mainHost][MainCookie], b.jar[sessionsHost][SessionsCookie]
	if w := b.do("GET", bobBack, nil, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("bob's callback: %d %s", w.Code, w.Body)
	}
	if l, _ := e.front.o.Logins.Main(b.jar[mainHost][MainCookie]); l == nil || l.Account.Name != "bob" {
		t.Fatalf("not bob: %+v", l)
	}
	if _, ok := e.front.o.Logins.Main(oldMain); ok {
		t.Error("alice's main sign-in outlived bob's sign-in")
	}
	if _, ok := e.front.o.Logins.Sessions(oldSess); ok {
		t.Error("alice's sessions-host cookie outlived bob's sign-in")
	}
	// And for a password sign-in after an OIDC one.
	bobMain := b.jar[mainHost][MainCookie]
	b.signIn("alice", "pw-a")
	if _, ok := e.front.o.Logins.Main(bobMain); ok {
		t.Error("bob's sign-in outlived alice's password sign-in")
	}
}

func TestOIDCCallbackRateLimit(t *testing.T) {
	e := newOIDCEnv(t)
	e.idp.Set(func(p *oidctest.Provider) { p.TokenStatus = 400 })
	b := e.browser()
	for i := range addrTries {
		if w := b.do("GET", b.oidcStart(e.idp, ""), nil, nil); w.Code != 403 {
			t.Fatalf("try %d: %d", i, w.Code)
		}
	}
	e.idp.Set(func(p *oidctest.Provider) { p.TokenStatus = 0 })
	if w := b.do("GET", b.oidcStart(e.idp, ""), nil, nil); w.Code != 429 || b.jar[mainHost][MainCookie] != "" {
		t.Errorf("past the limit: %d", w.Code)
	}
}

// Successes and the provider's or the directory's outages don't use up the tries.
func TestOIDCSuccessDoesntCount(t *testing.T) {
	e := newOIDCEnv(t)
	for i := range addrTries + 5 {
		b := e.browser()
		if w := b.oidcSignIn(e.idp, ""); w.StatusCode != http.StatusSeeOther {
			t.Fatalf("sign-in %d: %d", i, w.StatusCode)
		}
	}
	e.as("down")
	for i := range addrTries + 5 {
		b := e.browser()
		if w := b.do("GET", b.oidcStart(e.idp, ""), nil, nil); w.Code != 503 {
			t.Fatalf("outage %d counted", i)
		}
	}
}

func TestSignInPageShowsTheMethodsOn(t *testing.T) {
	e := newOIDCEnv(t)
	body := func() string { return e.browser().do("GET", mainOrigin+"/signin", nil, nil).Body.String() }
	if s := body(); !strings.Contains(s, "Sign in with Example ID") || !strings.Contains(s, `action="/signin"`) || !strings.Contains(s, "Or with your user name") {
		t.Errorf("both on: %s", s)
	}
	e.front.o.Password = nil
	if s := body(); !strings.Contains(s, "Sign in with Example ID") || strings.Contains(s, `type="password"`) {
		t.Errorf("OIDC only: %s", s)
	}
	e.front.o.Password, e.front.o.OIDC = e.pam, nil
	if s := body(); strings.Contains(s, "/signin/oidc") || !strings.Contains(s, `type="password"`) || strings.Contains(s, "Or with") {
		t.Errorf("password only: %s", s)
	}
	for _, p := range []string{"/signin/oidc", "/signin/oidc/callback?state=x&code=y"} {
		if w := e.browser().do("GET", mainOrigin+p, nil, nil); w.Code != 404 {
			t.Errorf("%s with OIDC off: %d", p, w.Code)
		}
	}
}

func TestOIDCCallbackURL(t *testing.T) {
	if got := OIDCCallback("atelier.example.org", true); got != "https://atelier.example.org/signin/oidc/callback" {
		t.Error(got)
	}
	if got := OIDCCallback("localhost:8080", false); got != "http://localhost:8080/signin/oidc/callback" {
		t.Error(got)
	}
}

func withState(back string, change func(string) string) string {
	u, _ := url.Parse(back)
	q := u.Query()
	q.Set("state", change(q.Get("state")))
	u.RawQuery = q.Encode()
	return u.String()
}

// flip changes the first character of s to another base64url one.
func flip(s string) string {
	c := byte('A')
	if s[0] == 'A' {
		c = 'B'
	}
	return string(c) + s[1:]
}

func TestOIDCFlowsInProgressAreBounded(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	var backs []string
	for range maxFlows + 3 {
		backs = append(backs, b.oidcStart(e.idp, ""))
		e.front.now = func(d time.Duration) func() time.Time { return func() time.Time { return time.Now().Add(d) } }(time.Duration(len(backs)) * time.Second)
	}
	if n := b.flowCookies(); n != maxFlows {
		t.Fatalf("%d flow cookies, want at most %d", n, maxFlows)
	}
	// The newest still completes; the oldest was dropped.
	if w := b.do("GET", backs[0], nil, nil); w.Code != 400 {
		t.Errorf("oldest flow: %d", w.Code)
	}
	if w := b.do("GET", backs[len(backs)-1], nil, nil); w.Code != http.StatusSeeOther {
		t.Errorf("newest flow: %d %s", w.Code, w.Body)
	}
	// A cookie that doesn't open is cleared at the next start.
	b2 := e.browser()
	b2.jar[mainHost] = map[string]string{flowCookiePrefix + "AAAAAAAAAAAAAAAA": "junk"}
	b2.oidcStart(e.idp, "")
	if _, ok := b2.jar[mainHost][flowCookiePrefix+"AAAAAAAAAAAAAAAA"]; ok || b2.flowCookies() != 1 {
		t.Errorf("junk flow cookie kept: %v", b2.jar[mainHost])
	}
}

// A forged callback's state can't name a cookie, or match one, that isn't its flow's.
func TestOIDCForgedStates(t *testing.T) {
	e := newOIDCEnv(t)
	b := e.browser()
	b.oidcStart(e.idp, "")
	for _, state := range []string{"", "short", "a;b=c, d e\x00fghijklmnop", strings.Repeat("A", 5000)} {
		w := b.do("GET", mainOrigin+"/signin/oidc/callback?state="+url.QueryEscape(state)+"&code=x", nil, nil)
		if w.Code != 400 || b.jar[mainHost][MainCookie] != "" {
			t.Errorf("state %.20q: %d", state, w.Code)
		}
	}
	if n := b.flowCookies(); n != 1 {
		t.Errorf("forged callbacks touched the real flow's cookie: %d left", n)
	}
}
