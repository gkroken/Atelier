package launcher

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
)

// usageBackend is cpuBackend that also reports memory.
type usageBackend struct {
	*cpuBackend
	memory int64
}

func (u *usageBackend) Usage(ctx context.Context, id string) (backend.Usage, error) {
	cpu, err := u.CPUTime(ctx, id)
	u.mu.Lock()
	defer u.mu.Unlock()
	return backend.Usage{CPU: cpu, Memory: u.memory}, err
}

// Usage is a CPU average over the readings of the last cpuWindow, and the memory of the
// latest reading; nothing until read, nothing after a failed read, and the average starts
// again when the counter goes back (the container restarted).
func TestUsage(t *testing.T) {
	be := &usageBackend{cpuBackend: &cpuBackend{fakeBackend: newFakeBackend(), used: map[string]time.Duration{}}, memory: 3 << 30}
	l := newLauncher(be)
	def, _ := ideServer(t, 200)
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := l.UsageOf(s.ID); ok {
		t.Fatal("usage before any reading")
	}
	now := time.Now().Add(time.Second)
	step := func(cores float64) {
		be.run(s.ContainerID, cores, time.Minute)
		now = now.Add(time.Minute)
		l.usageTick(context.Background(), now)
	}
	l.usageTick(context.Background(), now)
	if u, ok := l.UsageOf(s.ID); !ok || u.Span != 0 || u.Memory != 3<<30 {
		t.Fatalf("one reading: %+v %v (want memory, no CPU span)", u, ok)
	}
	step(0.5)
	if u, _ := l.UsageOf(s.ID); u.Span != time.Minute || math.Abs(u.Cores-0.5) > 1e-9 {
		t.Fatalf("two readings: %+v (want 0.5 cores over 1 min)", u)
	}
	for range 5 {
		step(2)
	}
	for range 3 {
		step(1)
	}
	// 9 minutes in: the window holds the last 5 minutes, 3 at 1 core and 2 at 2.
	if u, _ := l.UsageOf(s.ID); u.Span != cpuWindow || math.Abs(u.Cores-7.0/5) > 1e-9 {
		t.Fatalf("after 9 min: %+v (want 1.4 cores over %v)", u, cpuWindow)
	}
	be.mu.Lock()
	be.used[s.ContainerID] = 0 // restarted
	be.mu.Unlock()
	step(1)
	if u, _ := l.UsageOf(s.ID); u.Span != 0 {
		t.Fatalf("after the counter went back: %+v (want the average to start again)", u)
	}
	be.mu.Lock()
	be.err = errors.New("stats failed")
	be.mu.Unlock()
	step(1)
	if u, ok := l.UsageOf(s.ID); ok {
		t.Fatalf("a failed read still shows %+v", u)
	}
	be.mu.Lock()
	be.err = nil
	be.mu.Unlock()
	step(1)
	if err := l.Quit(context.Background(), "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	l.usageTick(context.Background(), now.Add(time.Minute))
	if _, ok := l.UsageOf(s.ID); ok {
		t.Error("an ended session still has usage")
	}
}
