package launcher

import (
	"context"
	"errors"
	"testing"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/ide"
)

var bobAcct = Account{Name: "bob", UID: 4400, GID: 4400, Home: "/home/bob"}

// adminLauncher has alice's and bob's sessions running and knut as the only admin.
func adminLauncher(t *testing.T) (l *Launcher, pol *fakePolicy, be *fakeBackend, st *MemStore, rec *recorder, aliceID, bobID string) {
	t.Helper()
	be, st, rec = newFakeBackend(), NewMemStore(), &recorder{}
	l = newLauncherWith(be, st)
	pol = &fakePolicy{admins: map[string]bool{"knut": true}}
	l.opts.Policy, l.opts.Audit = pol, rec
	def, _ := ideServer(t, 200)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	a, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.Start(context.Background(), bobAcct, def, "")
	if err != nil {
		t.Fatal(err)
	}
	return l, pol, be, st, rec, a.ID, b.ID
}

// The deny cases (CLAUDE.md): a user who isn't an admin, even one acting on their own
// session, gets ErrForbidden from every admin call and changes nothing; so does an
// admin check that fails, and an empty actor. No Policy: nobody is an admin.
func TestAdminDenied(t *testing.T) {
	l, pol, be, _, _, aliceID, bobID := adminLauncher(t)
	ctx := context.Background()
	lifecycle := len(be.lifecycle)
	calls := map[string]func(actor string) error{
		"list":          func(a string) error { _, err := l.AdminList(ctx, a); return err },
		"get":           func(a string) error { _, err := l.AdminGet(ctx, a, bobID); return err },
		"get own":       func(a string) error { _, err := l.AdminGet(ctx, a, aliceID); return err },
		"suspend":       func(a string) error { return l.AdminSuspend(ctx, a, bobID) },
		"terminate":     func(a string) error { return l.Terminate(ctx, a, bobID) },
		"terminate own": func(a string) error { return l.Terminate(ctx, a, aliceID) },
	}
	for name, call := range calls {
		for _, actor := range []string{"alice", "bob", ""} {
			if err := call(actor); !errors.Is(err, ErrForbidden) {
				t.Errorf("%s as %q: %v, want ErrForbidden", name, actor, err)
			}
		}
	}
	pol.adminErr = errors.New("sssd down")
	pol.admins["alice"] = true // would be a yes, but the check failed
	for name, call := range calls {
		if err := call("knut"); err == nil {
			t.Errorf("%s with a failing admin check succeeded", name)
		}
	}
	if len(be.removed) != 0 || len(be.lifecycle) != lifecycle {
		t.Errorf("a denied call changed something: removed %v, lifecycle %v", be.removed, be.lifecycle)
	}
	for _, id := range []string{aliceID, bobID} {
		if s, ok := l.Get(map[string]string{aliceID: "alice", bobID: "bob"}[id], id); !ok || s.State != StateRunning {
			t.Errorf("%s after denied calls: %+v %v", id, s, ok)
		}
	}
	l.opts.Policy = nil
	if yes, err := l.IsAdmin(ctx, "knut"); yes || err != nil {
		t.Errorf("no policy: IsAdmin = %v, %v", yes, err)
	}
}

// An admin lists everyone's sessions, suspends one (the row says by an admin, the
// event names the admin) and terminates another (ended as admin, event with actor).
// An unknown session is ErrNotFound.
func TestAdminActions(t *testing.T) {
	l, _, be, st, rec, aliceID, bobID := adminLauncher(t)
	ctx := context.Background()
	all, err := l.AdminList(ctx, "knut")
	if err != nil || len(all) != 2 {
		t.Fatalf("list: %v %v", all, err)
	}
	if err := l.AdminSuspend(ctx, "knut", bobID); err != nil {
		t.Fatal(err)
	}
	if s, _ := l.Get("bob", bobID); s.State != StateSuspended || s.SuspendedBy != SuspendedByAdmin || st.recs[bobID].SuspendedBy != SuspendedByAdmin {
		t.Errorf("after admin suspend: %+v", s)
	}
	if err := l.Terminate(ctx, "knut", aliceID); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Get("alice", aliceID); ok || len(be.removed) != 1 {
		t.Errorf("after terminate: listed %v, removed %v", ok, be.removed)
	}
	if r, ok := st.ended[aliceID]; !ok || r != EndAdmin {
		t.Errorf("ended as %q", r)
	}
	var sawSuspend, sawTerminate bool
	rec.mu.Lock()
	for _, e := range rec.events {
		switch {
		case e.Kind == audit.SessionSuspend && e.Session == bobID:
			sawSuspend = e.Actor == "knut" && e.Account == "bob" && e.Detail["by"] == "admin"
		case e.Kind == audit.SessionTerminate && e.Session == aliceID:
			sawTerminate = e.Actor == "knut" && e.Account == "alice"
		}
	}
	rec.mu.Unlock()
	if !sawSuspend || !sawTerminate {
		t.Errorf("events: suspend %v, terminate %v: %+v", sawSuspend, sawTerminate, rec.events)
	}
	if err := l.Terminate(ctx, "knut", "nosuchsession"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown session: %v", err)
	}
}
