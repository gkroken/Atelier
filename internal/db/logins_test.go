package db

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/login"
)

func loginsStore(t *testing.T) *Logins {
	t.Helper()
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	return NewLogins(pool)
}

func h(s string) [32]byte { return sha256.Sum256([]byte(s)) }

func TestLoginsRoundTrip(t *testing.T) {
	l := loginsStore(t)
	c := ctx(t)
	at := time.Now().Truncate(time.Microsecond)
	s := login.Saved{Main: h("m1"), Account: "alice", UID: 3000000000, Method: "oidc", Created: at, Seen: at}
	if err := l.Save(c, s); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(c, s); err == nil {
		t.Error("the same sign-in saved twice")
	}
	for _, k := range []string{"c1", "c2"} {
		if err := l.AddCookie(c, s.Main, h(k)); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.AddCookie(c, h("nobody"), h("c3")); err == nil {
		t.Error("cookie for an unknown sign-in saved")
	}
	later := at.Add(time.Hour)
	if err := l.Seen(c, s.Main, later); err != nil {
		t.Fatal(err)
	}
	if err := l.Seen(c, s.Main, at); err != nil { // older: ignored
		t.Fatal(err)
	}
	got, err := l.Load(c)
	if err != nil || len(got) != 1 {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	g := got[0]
	if g.Main != s.Main || g.Account != "alice" || g.UID != 3000000000 || g.Method != "oidc" || !g.Created.Equal(at) || !g.Seen.Equal(later) || len(g.Cookies) != 2 {
		t.Errorf("Load = %+v", g)
	}
	// A sign-in with no cookies loads too.
	if err := l.Save(c, login.Saved{Main: h("m2"), Account: "alice", UID: 3000000000, Method: "password", Created: at, Seen: at}); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.Load(c); len(got) != 2 {
		t.Errorf("Load = %d sign-ins", len(got))
	}
	// Delete takes its cookies along, and ignores unknown ones.
	if err := l.Delete(c, [][32]byte{s.Main, h("unknown")}); err != nil {
		t.Fatal(err)
	}
	var cookies int
	l.pool.QueryRow(c, `SELECT count(*) FROM login_cookies`).Scan(&cookies)
	if got, _ := l.Load(c); len(got) != 1 || cookies != 0 {
		t.Errorf("after delete: %d sign-ins, %d cookies", len(got), cookies)
	}
	if err := l.Delete(c, nil); err != nil {
		t.Error(err)
	}
}

// The whole store on PostgreSQL: sign in, restart, still signed in; sign out,
// restart, signed out.
func TestLoginStoreOnPostgres(t *testing.T) {
	l := loginsStore(t)
	var alice account.Account
	alice.Name, alice.UID, alice.GID, alice.Home = "alice", 3000000000, 3000000000, "/home/alice"
	resolve := func(name string) (account.Account, error) {
		if name == "alice" {
			return alice, nil
		}
		return account.Account{}, account.ErrNoAccount
	}
	quiet := slog.New(slog.DiscardHandler)
	s, err := login.NewPersistent(context.Background(), l, resolve, quiet)
	if err != nil {
		t.Fatal(err)
	}
	main, li := s.Create(alice, "password")
	cookie, _, ok := s.Redeem(s.Ticket(li, "/s/x/"))
	if !ok {
		t.Fatal("redeem")
	}
	s, err = login.NewPersistent(context.Background(), l, resolve, quiet)
	if err != nil {
		t.Fatal(err)
	}
	li, ok = s.Main(main)
	if !ok || li.Account.Name != "alice" {
		t.Fatalf("after restart: %v", ok)
	}
	if _, ok := s.Sessions(cookie); !ok {
		t.Error("sessions cookie after restart")
	}
	s.End(li)
	s, _ = login.NewPersistent(context.Background(), l, resolve, quiet)
	if _, ok := s.Main(main); ok {
		t.Error("signed in after sign-out and restart")
	}
	var rows int
	l.pool.QueryRow(context.Background(), `SELECT count(*) FROM logins`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d sign-in rows left", rows)
	}
}
