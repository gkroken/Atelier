package login

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type reviewerDelayedDeleteAck struct {
	*reviewerDelayedSave
	calls         atomic.Int32
	enteredDelete chan struct{}
	releaseDelete chan struct{}
	failRetry     bool
}

func (p *reviewerDelayedDeleteAck) Delete(ctx context.Context, mains [][32]byte) error {
	switch p.calls.Add(1) {
	case 1:
		// This deletion succeeds before the first Save inserts its row, but its
		// response reaches the caller only after the newer deletion retry failed.
		err := p.memPersist.Delete(ctx, mains)
		close(p.enteredDelete)
		select {
		case <-p.releaseDelete:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	case 2:
		if p.failRetry {
			return errDown
		}
		return p.memPersist.Delete(ctx, mains)
	default:
		return p.memPersist.Delete(ctx, mains)
	}
}

func TestReviewerOldDeleteAckCannotForgetNewDelete(t *testing.T) {
	t.Run("successful retry control", func(t *testing.T) { reviewerOldDeleteAck(t, false) })
	t.Run("failed retry", func(t *testing.T) { reviewerOldDeleteAck(t, true) })
}

func reviewerOldDeleteAck(t *testing.T, failRetry bool) {
	p := &reviewerDelayedDeleteAck{
		reviewerDelayedSave: &reviewerDelayedSave{memPersist: newMemPersist(), entered: make(chan struct{}), release: make(chan struct{})},
		enteredDelete:       make(chan struct{}), releaseDelete: make(chan struct{}),
		failRetry: failRetry,
	}
	clock := start()
	alice := acct("alice")
	s := persistent(t, p, accounts(alice), clock)
	first := make(chan string, 1)
	go func() { tok, _ := s.Create(alice, "password"); first <- tok }()
	<-p.entered
	*clock = clock.Add(time.Second)
	for range maxPerAccount - 1 {
		s.Create(alice, "password")
	}
	last := make(chan string, 1)
	go func() { tok, _ := s.Create(alice, "password"); last <- tok }()
	<-p.enteredDelete
	close(p.release)
	oldToken := <-first // late Save committed, its replacement delete failed
	close(p.releaseDelete)
	latestToken := <-last // old successful response now clears the newer pending delete
	if _, ok := s.Main(oldToken); ok {
		t.Fatal("allow control: oldest not capped in memory")
	}
	latest, ok := s.Main(latestToken)
	if !ok {
		t.Fatal("allow control: latest sign-in failed")
	}
	s.End(latest) // successful later database write; restore is now below the cap
	if _, ok := persistent(t, p, accounts(alice), clock).Main(oldToken); ok {
		t.Fatal("ended sign-in restored: old Delete response erased the newer failed retry")
	}
}
