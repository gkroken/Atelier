package launcher

import (
	"context"
	"sync"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
)

// usageEvery is how often RunUsage reads every running session; a variable only so
// tests can change it.
var usageEvery = time.Minute

// usageState is what RunUsage knows about one running session: cumulative CPU
// readings covering the last cpuWindow, and the memory of the latest reading.
type usageState struct {
	samples []cpuSample
	memory  int64
}

// Usage is what a running session has been using, as admins see it.
type Usage struct {
	// Cores is the CPU used, in cores, averaged over Span. Zero Span: not known yet
	// (it takes two readings, a minute apart).
	Cores float64
	Span  time.Duration
	// Memory is the working set at the last reading, in bytes.
	Memory int64
}

// RunUsage reads the CPU and memory of every running session once a minute, and
// once at the start, until ctx ends. Its own reads, separate from the idle timer's:
// what admins see must not change what the idle rule (validated per IDE) decides.
// A backend without UsageReader means nothing is shown.
func (l *Launcher) RunUsage(ctx context.Context) {
	if _, ok := l.be.(backend.UsageReader); !ok {
		return
	}
	l.usageTick(ctx, time.Now())
	t := time.NewTicker(usageEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.usageTick(ctx, time.Now())
		}
	}
}

// UsageOf is session id's latest usage; false if it has no reading (not running, or
// not read yet).
func (l *Launcher) UsageOf(id string) (Usage, bool) {
	l.usageMu.Lock()
	defer l.usageMu.Unlock()
	st := l.usage[id]
	if st == nil || len(st.samples) == 0 {
		return Usage{}, false
	}
	u := Usage{Memory: st.memory}
	first, last := st.samples[0], st.samples[len(st.samples)-1]
	if span := last.at.Sub(first.at); span > 0 {
		u.Span = span
		u.Cores = float64(last.used-first.used) / float64(span)
	}
	return u, true
}

// usageTick is one round of RunUsage at now.
func (l *Launcher) usageTick(ctx context.Context, now time.Time) {
	reader, ok := l.be.(backend.UsageReader)
	if !ok {
		return
	}
	l.mu.Lock()
	var cands []Session
	for _, s := range l.sessions {
		if s.State == StateRunning && s.ContainerID != "" {
			cands = append(cands, *s)
		}
	}
	l.mu.Unlock()

	got, read := make([]backend.Usage, len(cands)), make([]bool, len(cands))
	sem := make(chan struct{}, cpuReaders)
	var wg sync.WaitGroup
	for i, s := range cands {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			cctx, cancel := context.WithTimeout(ctx, cpuReadTimeout)
			defer cancel()
			u, err := reader.Usage(cctx, s.ContainerID)
			if err != nil {
				l.log.Debug("read session usage", "session", s.ID, "err", err)
				return
			}
			got[i], read[i] = u, true
		}()
	}
	wg.Wait()

	l.usageMu.Lock()
	defer l.usageMu.Unlock()
	old := l.usage
	l.usage = make(map[string]*usageState, len(cands))
	for i, s := range cands {
		if !read[i] {
			continue // a failed read shows nothing rather than an old figure
		}
		st := old[s.ID]
		if st == nil {
			st = &usageState{}
		}
		if n := len(st.samples); n > 0 && (got[i].CPU < st.samples[n-1].used || st.samples[0].at.Before(s.Since)) {
			st.samples = nil // restarted (resumed) since: the counter began again
		}
		st.samples = append(st.samples, cpuSample{at: now, used: got[i].CPU})
		for len(st.samples) > 1 && now.Sub(st.samples[1].at) >= cpuWindow {
			st.samples = st.samples[1:]
		}
		st.memory = got[i].Memory
		l.usage[s.ID] = st
	}
}
