package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/audit"
)

// what is an event without its time, for comparing.
func what(e audit.Event) string {
	return fmt.Sprintf("%s %s %s %v", e.Kind, e.Account, e.Addr, e.Detail)
}

// The audit log answers "who signed in, from where, and who was refused": each
// outcome of a password sign-in, and sign-out, is one event, with the client address
// and never the password.
func TestSignInsAreAudited(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("mallory", "guess-1")    // no such account
	b.signIn("alice", "wrong-pw-xyz") // wrong password
	b.signIn("disabled", "pw-d")      // PAM refuses the account
	b.signIn("down", "anything-123")  // PAM unavailable
	b.signIn("nss-down", "pw-n")      // account lookup unavailable
	b.signIn("ALICE", "pw-a")         // signs in as alice
	b.signIn("bob", "pw-b")           // replaces alice's sign-in on this browser
	b.do("POST", mainOrigin+"/signout", nil, nil)

	addr := "192.0.2.10"
	want := []string{
		"signin_refused mallory " + addr + " map[method:password reason:no_account]",
		"signin_refused alice " + addr + " map[method:password reason:wrong_password]",
		"signin_refused disabled " + addr + " map[method:password reason:account_not_allowed]",
		"signin_refused down " + addr + " map[method:password reason:unavailable]",
		"signin_refused nss-down " + addr + " map[method:password reason:unavailable]",
		"signin alice " + addr + " map[method:password]",
		"signout alice " + addr + " map[reason:replaced_by_new_sign_in]",
		"signin bob " + addr + " map[method:password]",
		"signout bob " + addr + " map[]",
	}
	got := e.audit.all()
	if len(got) != len(want) {
		var s []string
		for _, g := range got {
			s = append(s, what(g))
		}
		t.Fatalf("events:\n%s\nwant:\n%s", strings.Join(s, "\n"), strings.Join(want, "\n"))
	}
	for i := range want {
		if what(got[i]) != want[i] {
			t.Errorf("event %d = %q\nwant %q", i, what(got[i]), want[i])
		}
	}
	for _, ev := range got {
		if strings.Contains(fmt.Sprint(ev), "pw-") || strings.Contains(fmt.Sprint(ev), "guess-1") || strings.Contains(fmt.Sprint(ev), "wrong-pw") {
			t.Errorf("a password in the audit log: %+v", ev)
		}
	}
}

func TestRateLimitedSignInIsAudited(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	for range 20 {
		b.signIn("alice", "wrong-pw-xyz")
	}
	var limited int
	for _, ev := range e.audit.all() {
		if ev.Kind == audit.SignInRefused && strings.HasPrefix(ev.Detail["reason"], "rate_limited_") {
			limited++
		}
	}
	if limited == 0 {
		t.Error("no rate-limited refusal recorded")
	}
}

// Session starts and quits reach the same log, from the launcher.
func TestSessionsAreAudited(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	b.do("POST", mainOrigin+"/quit", map[string][]string{"id": {id}}, nil)
	var kinds []string
	for _, ev := range e.audit.all() {
		if ev.Session == id {
			kinds = append(kinds, ev.Kind+" "+ev.Account)
		}
	}
	if strings.Join(kinds, ", ") != "session_start alice, session_quit alice" {
		t.Errorf("session events: %v", kinds)
	}
}

// OIDC sign-ins are audited the same way: who, how, from where, and why refused.
func TestOIDCSignInsAreAudited(t *testing.T) {
	e := newOIDCEnv(t)
	e.as("nobody-here")
	e.browser().oidcSignIn(e.idp, "")
	e.as("disabled")
	e.browser().oidcSignIn(e.idp, "")
	e.as("alice")
	e.browser().oidcSignIn(e.idp, "")
	// A callback with no flow of its own in this browser.
	e.browser().do("GET", mainOrigin+oidcCallbackPath+"?code=x&state=y", nil, nil)

	addr := "192.0.2.10"
	want := []string{
		"signin_refused nobody-here " + addr + " map[method:oidc reason:no_account]",
		"signin_refused disabled " + addr + " map[method:oidc reason:account_not_allowed]",
		"signin alice " + addr + " map[method:oidc]",
		"signin_refused  " + addr + " map[method:oidc reason:no_flow]",
	}
	got := e.audit.all()
	if len(got) != len(want) {
		for _, g := range got {
			t.Log(what(g))
		}
		t.Fatalf("%d events, want %d", len(got), len(want))
	}
	for i := range want {
		if what(got[i]) != want[i] {
			t.Errorf("event %d = %q\nwant %q", i, what(got[i]), want[i])
		}
	}
}
