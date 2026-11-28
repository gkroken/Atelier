// Package login keeps who is signed in (spine #2). Lookups are in memory; with a
// Persist (spine #3, the user's Q4) every sign-in, sessions-host cookie and sign-out
// is also written to the database, so a restart or upgrade doesn't sign anyone out.
//
// A sign-in on the main host gets a main token (the main host's cookie). Opening a
// session goes through a single-use ticket: the main host makes one and redirects to
// the sessions host, which redeems it for a sessions token (that host's cookie). The
// two hosts never share a cookie (ADR-0016). Signing out ends the sign-in and every
// token made from it.
//
// Tokens are 256 random bits. Only their SHA-256 is kept, so neither the store nor the
// database ever holds a usable token. Tickets (one minute) are never persisted.
package login

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gkroken/Atelier/internal/account"
)

// Defaults: a person signs in once a week at most, and a forgotten browser is signed
// out after a day without use.
const (
	DefaultIdle   = 24 * time.Hour
	DefaultMax    = 7 * 24 * time.Hour
	TicketTTL     = time.Minute
	maxPerAccount = 50 // oldest sign-ins of an account are ended past this
)

// Login is one sign-in.
type Login struct {
	Account account.Account
	Method  string // "pam" or "oidc"
	Created time.Time

	seen     time.Time
	main     [32]byte
	sessions map[[32]byte]bool
	// savedSeen is the last-use time last written to the Persist.
	savedSeen time.Time
}

type ticket struct {
	login   *Login
	to      string
	expires time.Time
}

// Store holds the sign-ins.
type Store struct {
	Idle, Max time.Duration
	now       func() time.Time

	mu       sync.Mutex
	main     map[[32]byte]*Login
	sessions map[[32]byte]*Login
	tickets  map[[32]byte]ticket

	persist Persist
	log     *slog.Logger
	// deletes are ended sign-ins not yet deleted from the Persist: kept until a
	// delete succeeds, so a sign-out isn't undone by the next restart.
	// Each queued delete has a number (deleteSeq), so a delete's success clears only
	// the request it carried, never one queued again since (atelier-e3c5028-F2).
	deletes   map[[32]byte]uint64
	deleteSeq uint64
}

// Persist is where sign-ins outlive the process. Its writes happen outside the
// store's lock, each with its own bound.
type Persist interface {
	// Save records a new sign-in.
	Save(ctx context.Context, s Saved) error
	// AddCookie records a sessions-host token hash made from the sign-in main.
	AddCookie(ctx context.Context, main, cookie [32]byte) error
	// Seen records the sign-in's last use.
	Seen(ctx context.Context, main [32]byte, at time.Time) error
	// Delete removes sign-ins, with their cookies. Unknown ones are not an error.
	Delete(ctx context.Context, mains [][32]byte) error
	// Load returns every stored sign-in.
	Load(ctx context.Context) ([]Saved, error)
}

// Saved is a sign-in as stored: hashes only.
type Saved struct {
	Main    [32]byte
	Account string // the canonical name
	UID     int    // the account ID it signed in with
	Method  string
	Created time.Time
	Seen    time.Time
	Cookies [][32]byte
}

// Resolver looks an account up in the OS again, as at sign-in.
type Resolver func(name string) (account.Account, error)

const (
	// seenEvery: last use is written at most this often per sign-in. Idle expiry is a
	// day, so a minute's lag doesn't matter, and requests don't each cost a write.
	seenEvery     = time.Minute
	persistTimout = 5 * time.Second
)

// New returns an empty in-memory store with the default lifetimes.
func New() *Store {
	return &Store{
		Idle: DefaultIdle, Max: DefaultMax, now: time.Now,
		main: map[[32]byte]*Login{}, sessions: map[[32]byte]*Login{}, tickets: map[[32]byte]ticket{},
		deletes: map[[32]byte]uint64{}, log: slog.New(slog.DiscardHandler),
	}
}

// NewPersistent returns a store backed by p, holding the sign-ins p has that are
// still good: not expired, and whose account the OS still resolves to the same
// account ID (a deleted, refused or remapped account is signed out). A sign-in whose
// account can't be looked up just now (an NSS error other than "no such account") is
// left stored but not loaded: that person signs in again, and nobody is let in on a
// lookup that didn't happen.
func NewPersistent(ctx context.Context, p Persist, resolve Resolver, log *slog.Logger) (*Store, error) {
	s := New()
	if err := s.restore(ctx, p, resolve, log); err != nil {
		return nil, err
	}
	return s, nil
}

// restore attaches p to an empty store and loads what p holds.
func (s *Store) restore(ctx context.Context, p Persist, resolve Resolver, log *slog.Logger) error {
	s.persist, s.log = p, log
	saved, err := p.Load(ctx)
	if err != nil {
		return fmt.Errorf("load sign-ins: %w", err)
	}
	now := s.now()
	var loaded, signedOut, skipped int
	for _, sv := range saved {
		l := &Login{Method: sv.Method, Created: sv.Created, seen: sv.Seen, savedSeen: sv.Seen, main: sv.Main, sessions: map[[32]byte]bool{}}
		if s.expired(l, now) {
			s.queueDelete(sv.Main)
			continue
		}
		acct, err := resolve(sv.Account)
		switch {
		case errors.Is(err, account.ErrNoAccount) || errors.Is(err, account.ErrRefused):
			s.queueDelete(sv.Main)
			signedOut++
			continue
		case err != nil:
			log.Warn("sign-in not restored: account lookup failed; it stays stored for the next start", "account", sv.Account, "err", err)
			skipped++
			continue
		case acct.UID != sv.UID || acct.Name != sv.Account:
			s.queueDelete(sv.Main)
			signedOut++
			continue
		}
		l.Account = acct
		s.main[sv.Main] = l
		for _, c := range sv.Cookies {
			l.sessions[c] = true
			s.sessions[c] = l
		}
		loaded++
	}
	// The per-account cap holds after a restart too (atelier-e3c5028-N1).
	names := map[string]bool{}
	for _, l := range s.main {
		names[l.Account.Name] = true
	}
	for n := range names {
		s.capAccount(n)
	}
	s.flushDeletes()
	log.Info("sign-ins restored", "restored", loaded, "signed_out_account_changed", signedOut, "skipped", skipped)
	return nil
}

// do runs one Persist write with its own bound, logging a failure.
func (s *Store) do(what string, op func(context.Context) error) bool {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimout)
	defer cancel()
	if err := op(ctx); err != nil {
		s.log.Warn("sign-in store: "+what+" failed", "err", err)
		return false
	}
	return true
}

// queueDelete queues (or queues again) the delete of a sign-in. Called with s.mu
// held.
func (s *Store) queueDelete(h [32]byte) {
	s.deleteSeq++
	s.deletes[h] = s.deleteSeq
}

// deletePending sends the queued deletes, and on success clears each one only if it
// hasn't been queued again meanwhile. It returns how many remain pending. Called
// without s.mu held.
func (s *Store) deletePending(ctx context.Context) (int, error) {
	s.mu.Lock()
	sent := make(map[[32]byte]uint64, len(s.deletes))
	mains := make([][32]byte, 0, len(s.deletes))
	for h, n := range s.deletes {
		sent[h] = n
		mains = append(mains, h)
	}
	s.mu.Unlock()
	if len(mains) == 0 {
		return 0, nil
	}
	err := s.persist.Delete(ctx, mains)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		for h, n := range sent {
			if s.deletes[h] == n {
				delete(s.deletes, h)
			}
		}
	}
	return len(s.deletes), err
}

// flushDeletes deletes ended sign-ins from the Persist; failures are kept to retry.
// Called without s.mu held.
func (s *Store) flushDeletes() {
	if s.persist == nil {
		return
	}
	s.do("sign-out", func(ctx context.Context) error { _, err := s.deletePending(ctx); return err })
}

// touch writes l's last use if it's due. Called without s.mu held.
func (s *Store) touch(l *Login) {
	if s.persist == nil || l == nil {
		return
	}
	s.mu.Lock()
	due := l.seen.Sub(l.savedSeen) >= seenEvery
	at, main := l.seen, l.main
	if due {
		l.savedSeen = at
	}
	s.mu.Unlock()
	if due && s.do("last use", func(ctx context.Context) error { return s.persist.Seen(ctx, main, at) }) {
		// The database answers: a good moment to retry a sign-out that didn't reach
		// it (atelier-e3c5028-F1).
		s.flushDeletes()
	}
}

// Run retries pending sign-out deletes and ends expired sign-ins every interval
// until ctx ends, so neither waits for someone to sign in or out. main runs it.
func (s *Store) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.mu.Lock()
			s.sweep(s.now())
			s.mu.Unlock()
			s.flushDeletes()
		}
	}
}

// Flush makes a last attempt, bounded by ctx, at sign-out deletes that haven't
// reached the database, and reports how many are still pending. main calls it at
// shutdown: one still pending would be signed in again by the next start.
func (s *Store) Flush(ctx context.Context) int {
	if s.persist == nil {
		return 0
	}
	n, _ := s.deletePending(ctx)
	return n
}

func newToken() (string, [32]byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails on Linux (Go 1.24+)
	t := base64.RawURLEncoding.EncodeToString(b)
	return t, sha256.Sum256([]byte(t))
}

func hash(token string) [32]byte { return sha256.Sum256([]byte(token)) }

// Create signs acct in and returns the main token. Always a new token: a token from
// before sign-in never becomes a signed-in one (no session fixation).
//
// With a Persist, a sign-in that can't be saved still works until the next restart.
func (s *Store) Create(acct account.Account, method string) (string, *Login) {
	s.mu.Lock()
	now := s.now()
	s.sweep(now)
	tok, h := newToken()
	l := &Login{Account: acct, Method: method, Created: now, seen: now, savedSeen: now, main: h, sessions: map[[32]byte]bool{}}
	s.main[h] = l
	s.capAccount(acct.Name)
	s.mu.Unlock()
	if s.persist != nil {
		sv := Saved{Main: h, Account: acct.Name, UID: acct.UID, Method: method, Created: now, Seen: now}
		s.do("save sign-in", func(ctx context.Context) error { return s.persist.Save(ctx, sv) })
		// Ended while it was being saved (the cap, by a concurrent sign-in): its delete
		// may have run before the row existed, so delete it again now that it does
		// (atelier-e3c5028-F2).
		s.mu.Lock()
		if s.main[h] != l {
			s.queueDelete(h)
		}
		s.mu.Unlock()
		s.flushDeletes()
	}
	return tok, l
}

// Main returns the sign-in for a main-host token, and marks it used.
func (s *Store) Main(token string) (*Login, bool) {
	s.mu.Lock()
	l := s.main[hash(token)]
	ok := s.use(l)
	s.mu.Unlock()
	s.after(l, ok)
	return l, ok
}

// after does the Persist writes a lookup made due: last use, or the delete of a
// sign-in it found expired.
func (s *Store) after(l *Login, ok bool) {
	if ok {
		s.touch(l)
	} else if l != nil {
		s.flushDeletes()
	}
}

// Sessions returns the sign-in for a sessions-host token, and marks it used.
func (s *Store) Sessions(token string) (*Login, bool) {
	s.mu.Lock()
	l := s.sessions[hash(token)]
	ok := s.use(l)
	s.mu.Unlock()
	s.after(l, ok)
	return l, ok
}

// use checks l is live, ending it if it has expired. Called with s.mu held.
func (s *Store) use(l *Login) bool {
	if l == nil {
		return false
	}
	now := s.now()
	if s.expired(l, now) {
		s.end(l)
		return false
	}
	l.seen = now
	return true
}

func (s *Store) expired(l *Login, now time.Time) bool {
	return now.Sub(l.seen) >= s.Idle || now.Sub(l.Created) >= s.Max
}

// Ticket makes a single-use ticket for l to carry to the sessions host, which will
// send the browser on to path to. It expires after TicketTTL.
func (s *Store) Ticket(l *Login, to string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, h := newToken()
	s.tickets[h] = ticket{login: l, to: to, expires: s.now().Add(TicketTTL)}
	return tok
}

// Redeem uses up a ticket and returns a new sessions-host token for its sign-in, and
// the path the ticket was for. A used, expired or unknown ticket, or one whose
// sign-in has ended, is refused.
//
// With a Persist, a cookie that can't be saved works until the next restart; after
// it, the sessions host sends the browser through a new ticket.
func (s *Store) Redeem(t string) (token, to string, ok bool) {
	s.mu.Lock()
	h := hash(t)
	tk, found := s.tickets[h]
	delete(s.tickets, h)
	if !found || !s.now().Before(tk.expires) || s.main[tk.login.main] != tk.login || !s.use(tk.login) {
		s.mu.Unlock()
		if found {
			s.flushDeletes()
		}
		return "", "", false
	}
	tok, sh := newToken()
	s.sessions[sh] = tk.login
	tk.login.sessions[sh] = true
	main := tk.login.main
	s.mu.Unlock()
	if s.persist != nil {
		s.do("save sessions cookie", func(ctx context.Context) error { return s.persist.AddCookie(ctx, main, sh) })
	}
	return tok, tk.to, true
}

// End signs l out, with every token and ticket made from it.
//
// With a Persist, the sign-in is deleted there too; a delete that fails is retried at
// every later write until it succeeds, so a sign-out is never undone by a restart that
// happens after the database is back.
func (s *Store) End(l *Login) {
	s.mu.Lock()
	s.end(l)
	s.mu.Unlock()
	s.flushDeletes()
}

// end forgets l and queues its delete. Called with s.mu held.
func (s *Store) end(l *Login) {
	if s.persist != nil {
		s.queueDelete(l.main)
	}
	delete(s.main, l.main)
	for h := range l.sessions {
		delete(s.sessions, h)
	}
	for h, t := range s.tickets {
		if t.login == l {
			delete(s.tickets, h)
		}
	}
}

// sweep ends expired sign-ins and drops expired tickets. Called with s.mu held.
func (s *Store) sweep(now time.Time) {
	for _, l := range s.main {
		if s.expired(l, now) {
			s.end(l)
		}
	}
	for h, t := range s.tickets {
		if !now.Before(t.expires) {
			delete(s.tickets, h)
		}
	}
}

// capAccount ends the oldest sign-ins of name beyond maxPerAccount. Called with s.mu
// held.
func (s *Store) capAccount(name string) {
	var mine []*Login
	for _, l := range s.main {
		if l.Account.Name == name {
			mine = append(mine, l)
		}
	}
	for len(mine) > maxPerAccount {
		oldest := 0
		for i, l := range mine {
			if l.Created.Before(mine[oldest].Created) {
				oldest = i
			}
		}
		s.end(mine[oldest])
		mine = append(mine[:oldest], mine[oldest+1:]...)
	}
}
