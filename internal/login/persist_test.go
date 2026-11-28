package login

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/account"
)

// memPersist is a Persist in memory, standing in for the database across "restarts".
type memPersist struct {
	mu      sync.Mutex
	rows    map[[32]byte]*Saved
	seen    int // Seen calls
	failDel int // Delete calls that fail
	failAll bool
}

func newMemPersist() *memPersist { return &memPersist{rows: map[[32]byte]*Saved{}} }

var errDown = errors.New("database down")

func (m *memPersist) Save(_ context.Context, s Saved) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return errDown
	}
	if _, dup := m.rows[s.Main]; dup {
		return errors.New("duplicate")
	}
	m.rows[s.Main] = &s
	return nil
}
func (m *memPersist) AddCookie(_ context.Context, main, cookie [32]byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return errDown
	}
	r, ok := m.rows[main]
	if !ok {
		return errors.New("no such sign-in")
	}
	r.Cookies = append(r.Cookies, cookie)
	return nil
}
func (m *memPersist) Seen(_ context.Context, main [32]byte, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return errDown
	}
	m.seen++
	if r, ok := m.rows[main]; ok && at.After(r.Seen) {
		r.Seen = at
	}
	return nil
}
func (m *memPersist) Delete(_ context.Context, mains [][32]byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll || m.failDel > 0 {
		m.failDel--
		return errDown
	}
	for _, h := range mains {
		delete(m.rows, h)
	}
	return nil
}
func (m *memPersist) Load(context.Context) ([]Saved, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return nil, errDown
	}
	var out []Saved
	for _, r := range m.rows {
		c := *r
		c.Cookies = append([][32]byte(nil), r.Cookies...)
		out = append(out, c)
	}
	return out, nil
}
func (m *memPersist) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

// accounts is an OS with these accounts.
func accounts(as ...account.Account) Resolver {
	return func(name string) (account.Account, error) {
		for _, a := range as {
			if a.Name == name {
				return a, nil
			}
		}
		return account.Account{}, account.ErrNoAccount
	}
}

// persistent is a store on p at the given clock, as after a (re)start.
func persistent(t *testing.T, p Persist, resolve Resolver, clock *time.Time) *Store {
	t.Helper()
	s := New()
	s.now = func() time.Time { return *clock }
	if err := s.restore(context.Background(), p, resolve, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return s
}

func start() *time.Time {
	c := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	return &c
}

// signIn signs alice in and opens the sessions host, returning both tokens.
func signIn(t *testing.T, s *Store, a account.Account) (main, cookie string) {
	t.Helper()
	main, l := s.Create(a, "password")
	cookie, _, ok := s.Redeem(s.Ticket(l, "/s/x/"))
	if !ok {
		t.Fatal("redeem")
	}
	return main, cookie
}

// The user's Q4: a restart doesn't sign anyone out, on either host.
func TestSignInsSurviveARestart(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	main, cookie := signIn(t, persistent(t, p, accounts(alice), clock), alice)

	*clock = clock.Add(time.Hour)
	s := persistent(t, p, accounts(alice), clock)
	l, ok := s.Main(main)
	if !ok || l.Account.Name != "alice" || l.Method != "password" {
		t.Fatalf("main token after restart: %+v, %v", l, ok)
	}
	if l2, ok := s.Sessions(cookie); !ok || l2 != l {
		t.Errorf("sessions cookie after restart: %v", ok)
	}
	// And signing out still ends both, for good.
	s.End(l)
	s = persistent(t, p, accounts(alice), clock)
	if _, ok := s.Main(main); ok {
		t.Error("main token works after sign-out and restart")
	}
	if _, ok := s.Sessions(cookie); ok {
		t.Error("sessions cookie works after sign-out and restart")
	}
	if p.count() != 0 {
		t.Errorf("%d rows left", p.count())
	}
}

// Only hashes are stored.
func TestPersistHoldsNoTokens(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	main, cookie := signIn(t, persistent(t, p, accounts(alice), clock), alice)
	dump := fmt.Sprintf("%+v", p.rows)
	for _, r := range p.rows {
		dump += fmt.Sprintf("%+v", *r)
	}
	for _, tok := range []string{main, cookie} {
		if containsToken(dump, tok) {
			t.Errorf("a token is stored in the clear")
		}
	}
}

func containsToken(dump, tok string) bool {
	for i := 0; i+len(tok) <= len(dump); i++ {
		if dump[i:i+len(tok)] == tok {
			return true
		}
	}
	return false
}

// Expiry is the same after a restart: idle and absolute limits count from the
// stored times, and expired sign-ins are deleted.
func TestExpiryAcrossARestart(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	idle, _ := signIn(t, persistent(t, p, accounts(alice), clock), alice)
	*clock = clock.Add(DefaultIdle) // a day without use
	s := persistent(t, p, accounts(alice), clock)
	// Deleted at the restart itself, not only when someone presents it.
	if p.count() != 0 || len(s.main) != 0 {
		t.Errorf("expired sign-in kept at restart: %d rows, %d in memory", p.count(), len(s.main))
	}
	if _, ok := s.Main(idle); ok {
		t.Error("idle sign-in restored")
	}

	// Used every half day, it still ends after the week.
	p, clock = newMemPersist(), start()
	busy, _ := signIn(t, persistent(t, p, accounts(alice), clock), alice)
	for range 13 {
		*clock = clock.Add(12 * time.Hour)
		s := persistent(t, p, accounts(alice), clock)
		if _, ok := s.Main(busy); !ok {
			t.Fatalf("in use, signed out at %v", clock)
		}
	}
	*clock = clock.Add(12 * time.Hour) // 7 days
	if _, ok := persistent(t, p, accounts(alice), clock).Main(busy); ok {
		t.Error("sign-in outlived DefaultMax across restarts")
	}
}

// A restart re-checks the account with the OS, as a sign-in does.
func TestRestartReChecksTheAccount(t *testing.T) {
	alice := acct("alice")
	remapped := alice
	remapped.UID = 7777
	busy := errors.New("nss: temporary failure")
	for _, tc := range []struct {
		name    string
		resolve Resolver
		ok      bool
		kept    bool // still stored afterwards
	}{
		{"same account", accounts(alice), true, true},
		{"account deleted", accounts(), false, false},
		{"account refused", func(string) (account.Account, error) { return account.Account{}, account.ErrRefused }, false, false},
		{"account ID remapped", accounts(remapped), false, false},
		{"lookup failing for now", func(string) (account.Account, error) { return account.Account{}, busy }, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, clock := newMemPersist(), start()
			main, _ := signIn(t, persistent(t, p, accounts(alice), clock), alice)
			s := persistent(t, p, tc.resolve, clock)
			if _, ok := s.Main(main); ok != tc.ok {
				t.Errorf("signed in after restart: %v, want %v", ok, tc.ok)
			}
			if kept := p.count() == 1; kept != tc.kept {
				t.Errorf("still stored: %v, want %v", kept, tc.kept)
			}
		})
	}
}

// A sign-out whose delete fails is ended at once in memory, and the delete is
// retried until it succeeds: the next restart doesn't bring it back.
func TestFailedSignOutDeleteIsRetried(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice, bob := acct("alice"), acct("bob")
	s := persistent(t, p, accounts(alice, bob), clock)
	main, l := s.Create(alice, "password")
	p.failDel = 1
	s.End(l)
	if _, ok := s.Main(main); ok {
		t.Fatal("signed in after sign-out")
	}
	if p.count() != 1 {
		t.Fatalf("delete should have failed once; %d rows", p.count())
	}
	s.Create(bob, "password") // any later write retries it
	if _, ok := persistent(t, p, accounts(alice, bob), clock).Main(main); ok {
		t.Error("sign-out undone by a restart")
	}
}

// Last use is written at most once a minute per sign-in, not on every request.
func TestLastUseIsWrittenSparingly(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	main, _ := s.Create(alice, "password")
	for range 30 {
		*clock = clock.Add(time.Second)
		s.Main(main)
	}
	if p.seen != 0 {
		t.Errorf("%d last-use writes in 30 s", p.seen)
	}
	*clock = clock.Add(seenEvery)
	s.Main(main)
	if p.seen != 1 {
		t.Errorf("%d last-use writes after a minute, want 1", p.seen)
	}
	// What was written counts after a restart: still signed in 23 h later, as the
	// stored last use is 31 s + 1 min after sign-in.
	*clock = clock.Add(DefaultIdle - time.Minute)
	if _, ok := persistent(t, p, accounts(alice), clock).Main(main); !ok {
		t.Error("stored last use not honoured")
	}
}

// With the database down, sign-in still works (until a restart); nothing panics.
func TestSignInWorksWithTheDatabaseDown(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	p.failAll = true
	main, cookie := signIn(t, s, alice)
	if _, ok := s.Main(main); !ok {
		t.Error("main token")
	}
	if _, ok := s.Sessions(cookie); !ok {
		t.Error("sessions cookie")
	}
	// And a store can't start on a database it can't read.
	if err := New().restore(context.Background(), p, accounts(alice), slog.New(slog.DiscardHandler)); !errors.Is(err, errDown) {
		t.Errorf("restore = %v", err)
	}
}

// A sign-in that expires on a lookup is deleted from the database then, not left.
func TestExpiredOnLookupIsDeleted(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	main, _ := s.Create(alice, "password")
	*clock = clock.Add(DefaultIdle)
	if _, ok := s.Main(main); ok {
		t.Fatal("expired sign-in accepted")
	}
	if p.count() != 0 {
		t.Errorf("%d rows left", p.count())
	}
}

// The usual case: after a failed sign-out delete, nobody signs in or out, but someone
// keeps working. Their last-use write finds the database back and retries the
// delete (atelier-e3c5028-F1, the reviewer's probe).
func TestFailedSignOutDeleteIsRetriedByOrdinaryUse(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice, bob := acct("alice"), acct("bob")
	s := persistent(t, p, accounts(alice, bob), clock)
	aliceMain, la := s.Create(alice, "password")
	bobMain, _ := s.Create(bob, "password")
	p.failDel = 1
	s.End(la)
	for range 3 {
		*clock = clock.Add(time.Minute)
		s.Main(bobMain)
	}
	if _, ok := persistent(t, p, accounts(alice, bob), clock).Main(aliceMain); ok {
		t.Error("alice's sign-out undone by a restart")
	}
}

// With nobody using Atelier at all, Run retries it.
func TestRunRetriesSignOutDeletes(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	_, la := s.Create(alice, "password")
	p.failDel = 1
	s.End(la)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, time.Millisecond); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for p.count() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if p.count() != 0 {
		t.Error("Run didn't retry the delete")
	}
}

// Run also ends sign-ins that expired with nobody presenting them.
func TestRunEndsExpiredSignIns(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	s.Create(alice, "password")
	*clock = clock.Add(DefaultIdle)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, time.Millisecond); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for p.count() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if p.count() != 0 {
		t.Error("expired sign-in still stored")
	}
}

// Shutdown's last attempt: it flushes what it can and reports what it can't.
func TestFlushAtShutdown(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	_, la := s.Create(alice, "password")
	p.failDel = 2 // End's attempt and Flush's first
	s.End(la)
	if n := s.Flush(context.Background()); n != 1 || p.count() != 1 {
		t.Errorf("Flush with the database down = %d pending, %d rows", n, p.count())
	}
	if n := s.Flush(context.Background()); n != 0 || p.count() != 0 {
		t.Errorf("Flush = %d pending, %d rows", n, p.count())
	}
	if n := New().Flush(context.Background()); n != 0 {
		t.Errorf("in-memory Flush = %d", n)
	}
}

// The per-account cap holds after a restart (atelier-e3c5028-N1).
func TestCapHoldsAfterRestore(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	for range maxPerAccount {
		*clock = clock.Add(time.Second)
		s.Create(alice, "password")
	}
	// More stored than the cap, as a dormant sign-in coming back would make it.
	extra := Saved{Main: hash("extra"), Account: "alice", UID: alice.UID, Method: "password", Created: start().Add(-time.Hour), Seen: *clock}
	p.Save(context.Background(), extra)
	r := persistent(t, p, accounts(alice), clock)
	if n := len(r.main); n != maxPerAccount {
		t.Errorf("%d sign-ins restored, cap %d", n, maxPerAccount)
	}
	if _, ok := r.main[extra.Main]; ok {
		t.Error("the oldest sign-in survived the cap")
	}
	if p.count() != maxPerAccount {
		t.Errorf("%d stored", p.count())
	}
}
