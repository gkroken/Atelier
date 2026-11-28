package login

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A successful ordinary last-use write after recovery must also retry sign-out.
func TestReviewerRecoveredSeenRetriesSignOut(t *testing.T) {
	p, clock := newMemPersist(), start()
	alice, bob := acct("alice"), acct("bob")
	s := persistent(t, p, accounts(alice, bob), clock)
	main, li := s.Create(alice, "password")
	other, _ := s.Create(bob, "password")
	p.failDel = 1
	s.End(li)
	if _, ok := s.Main(main); ok {
		t.Fatal("sign-out did not end in memory")
	}
	*clock = clock.Add(2 * time.Minute)
	if _, ok := s.Main(other); !ok {
		t.Fatal("allow control: other sign-in stopped working")
	}
	if p.seen != 1 {
		t.Fatal("allow control: recovered last-use write did not succeed")
	}
	if _, ok := persistent(t, p, accounts(alice, bob), clock).Main(main); ok {
		t.Fatal("sign-out returned after restart despite a successful later persistence write")
	}
}

type reviewerDelayedSave struct {
	*memPersist
	first   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (p *reviewerDelayedSave) Save(ctx context.Context, sv Saved) error {
	if p.first.CompareAndSwap(false, true) {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return p.memPersist.Save(ctx, sv)
}

// A slow first Save can complete after capAccount has successfully deleted it.
func TestReviewerCapDeleteCannotBeUndoneByLateSave(t *testing.T) {
	p := &reviewerDelayedSave{memPersist: newMemPersist(), entered: make(chan struct{}), release: make(chan struct{})}
	clock := start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	done := make(chan string, 1)
	go func() { tok, _ := s.Create(alice, "password"); done <- tok }()
	<-p.entered
	*clock = clock.Add(time.Second)
	var last string
	for range maxPerAccount {
		last, _ = s.Create(alice, "password")
	}
	close(p.release)
	tok := <-done
	if _, ok := s.Main(tok); ok {
		t.Fatal("allow control: oldest was not capped in memory")
	}
	latest, ok := s.Main(last)
	if !ok {
		t.Fatal("allow control: newest sign-in was ended")
	}
	// Leave fewer than the cap in memory, so enforcing the cap at restore alone
	// cannot conceal the stale saved row: this entry was already ended earlier.
	s.End(latest)
	restored := persistent(t, p, accounts(alice), clock)
	if _, ok := restored.Main(tok); ok {
		t.Fatal("oldest sign-in returned after restart: Delete completed before its delayed Save")
	}
}
