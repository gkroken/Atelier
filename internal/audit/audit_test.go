package audit

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

type memSink struct {
	mu      sync.Mutex
	got     []Event
	fail    bool
	block   chan struct{} // when set, Write waits for it
	batches []int
}

func (m *memSink) Write(ctx context.Context, b []Event) error {
	if m.block != nil {
		select {
		case <-m.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("database down")
	}
	m.got = append(m.got, b...)
	m.batches = append(m.batches, len(b))
	return nil
}

func (m *memSink) n() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.got)
}

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func run(a *Async) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestEventsReachTheSink(t *testing.T) {
	sink := &memSink{}
	a := NewAsync(sink, 10, quiet())
	stop := run(a)
	a.Record(Event{Kind: SignIn, Account: "alice", Addr: "10.0.0.1", Detail: map[string]string{"method": "oidc"}})
	waitFor(t, func() bool { return sink.n() == 1 })
	stop()
	e := sink.got[0]
	if e.Kind != SignIn || e.Account != "alice" || e.Detail["method"] != "oidc" || e.At.IsZero() {
		t.Errorf("event %+v", e)
	}
}

// A slow or absent database never holds up the request that records: a full queue
// drops events rather than wait.
func TestRecordNeverBlocks(t *testing.T) {
	sink := &memSink{block: make(chan struct{})}
	a := NewAsync(sink, 2, quiet())
	stop := run(a)
	start := time.Now()
	for range 100 {
		a.Record(Event{Kind: SignIn})
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("100 Records took %v against a stuck database", d)
	}
	if a.dropped.Load() == 0 {
		t.Error("nothing dropped from a full queue")
	}
	close(sink.block)
	stop()
}

// Events queued at shutdown are written before Run returns.
func TestRunDrainsAtShutdown(t *testing.T) {
	sink := &memSink{}
	a := NewAsync(sink, 50, quiet())
	for range 30 {
		a.Record(Event{Kind: SessionQuit})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already shutting down
	a.Run(ctx)
	if sink.n() != 30 {
		t.Errorf("%d of 30 written at shutdown", sink.n())
	}
}

func TestBatches(t *testing.T) {
	sink := &memSink{}
	a := NewAsync(sink, 500, quiet())
	for range 250 {
		a.Record(Event{Kind: SignIn})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.Run(ctx)
	for _, n := range sink.batches {
		if n > batchSize {
			t.Errorf("batch of %d", n)
		}
	}
	if sink.n() != 250 || len(sink.batches) < 3 {
		t.Errorf("%d events in %v", sink.n(), sink.batches)
	}
}

// A failing database loses that batch, not the writer.
func TestSinkErrorsDontStopTheWriter(t *testing.T) {
	sink := &memSink{fail: true}
	a := NewAsync(sink, 10, quiet())
	stop := run(a)
	a.Record(Event{Kind: SignIn})
	time.Sleep(20 * time.Millisecond)
	sink.mu.Lock()
	sink.fail = false
	sink.mu.Unlock()
	a.Record(Event{Kind: SignOut})
	waitFor(t, func() bool { return sink.n() == 1 })
	stop()
	if sink.got[0].Kind != SignOut {
		t.Errorf("got %+v", sink.got)
	}
}

// An event can't carry a payload: fields are clipped and details capped.
func TestEventsAreBounded(t *testing.T) {
	long := strings.Repeat("é", 300) // 600 bytes
	d := map[string]string{}
	for i := range 40 {
		d[strings.Repeat("k", i+1)] = long
	}
	e := bounded(Event{Kind: long, Account: long, Detail: d})
	if len(e.Kind) > maxField || len(e.Account) > maxField || len(e.Detail) != maxDetails {
		t.Errorf("kind %d bytes, account %d, %d details", len(e.Kind), len(e.Account), len(e.Detail))
	}
	for k, v := range e.Detail {
		if len(k) > maxField || len(v) > maxField || !strings.HasPrefix(long, v) {
			t.Errorf("detail %q: %d bytes, valid prefix %v", k, len(v), strings.HasPrefix(long, v))
		}
	}
}
