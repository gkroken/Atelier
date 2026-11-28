package launcher

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/ide"
)

// fakePolicy grants each user what grants says.
type fakePolicy struct {
	mu       sync.Mutex
	grants   map[string]Grant
	err      error
	admins   map[string]bool
	adminErr error
}

func (p *fakePolicy) Admin(_ context.Context, user string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.admins[user], p.adminErr
}

func (p *fakePolicy) Grant(_ context.Context, user string) (Grant, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.grants[user], p.err
}

var (
	small = Profile{Name: "small", Title: "Small", CPUs: 2, Memory: 8 << 30}
	large = Profile{Name: "large", Title: "Large", CPUs: 8, Memory: 64 << 30}
)

func limitedLauncher(t *testing.T, g Grant) (*Launcher, *fakeBackend, *MemStore, *fakePolicy) {
	t.Helper()
	be, st := newFakeBackend(), NewMemStore()
	pol := &fakePolicy{grants: map[string]Grant{"alice": g}}
	l := newLauncherWith(be, st)
	l.opts.Policy = pol
	return l, be, st, pol
}

// A granted profile's limits reach the container, the row and the session.
func TestStartAppliesTheProfile(t *testing.T) {
	l, be, st, _ := limitedLauncher(t, Grant{Limited: true, Profiles: []Profile{small, large}, Cap: 4})
	def, _ := ideServer(t, 200)
	for _, tc := range []struct{ ask, want string }{{"large", "large"}, {"", "small"}} {
		s, err := l.Start(context.Background(), alice, def, tc.ask)
		if err != nil {
			t.Fatal(err)
		}
		spec := be.specs[s.ContainerID]
		p := map[string]Profile{"small": small, "large": large}[tc.want]
		if spec.CPUs != p.CPUs || spec.Memory != p.Memory || s.Profile != tc.want {
			t.Errorf("asked %q: spec %d CPUs %d bytes, session %q; want %s", tc.ask, spec.CPUs, spec.Memory, s.Profile, tc.want)
		}
		if r, _ := liveRecord(t, st, s.ID); r.Profile != tc.want || r.CPUs != p.CPUs || r.Memory != p.Memory {
			t.Errorf("row %+v", r)
		}
	}
}

// The deny cases: a profile not granted, any profile when none is granted, a profile
// named when there are no limits, and a policy that can't decide. Nothing is created.
func TestStartRefusesWhatIsntGranted(t *testing.T) {
	def, _ := ideServer(t, 200)
	for _, tc := range []struct {
		name    string
		grant   Grant
		polErr  error
		profile string
		want    error
	}{
		{"profile not granted", Grant{Limited: true, Profiles: []Profile{small}, Cap: 4}, nil, "large", ErrProfile},
		{"made-up profile", Grant{Limited: true, Profiles: []Profile{small}, Cap: 4}, nil, "huge", ErrProfile},
		{"nothing granted", Grant{Limited: true, Cap: 4}, nil, "", ErrProfile},
		{"profile without limits", Grant{Cap: 4}, nil, "small", ErrProfile},
		{"policy fails", Grant{}, errors.New("NSS down"), "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, be, _, pol := limitedLauncher(t, tc.grant)
			pol.err = tc.polErr
			_, err := l.Start(context.Background(), alice, def, tc.profile)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Errorf("err %v, want %v", err, tc.want)
			}
			if len(be.specs) != 0 {
				t.Errorf("created %d containers", len(be.specs))
			}
		})
	}
}

// At the cap a start is refused, with the cap in the error; suspended sessions don't
// count; another user's sessions don't count.
func TestStartCap(t *testing.T) {
	l, _, _, pol := limitedLauncher(t, Grant{Cap: 2})
	pol.grants["bob"] = Grant{Cap: 2}
	bob := Account{Name: "bob", UID: 5000, GID: 5000, Home: "/home/bob"}
	def, _ := ideServer(t, 200)
	a, _ := l.Start(context.Background(), alice, def, "")
	l.Start(context.Background(), alice, def, "")
	l.Start(context.Background(), bob, def, "")
	_, err := l.Start(context.Background(), alice, def, "")
	var capErr AtCapError
	if !errors.Is(err, ErrAtCap) || !errors.As(err, &capErr) || capErr.Cap != 2 {
		t.Fatalf("third start: %v", err)
	}
	if err := l.Suspend(context.Background(), "alice", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Start(context.Background(), alice, def, ""); err != nil {
		t.Errorf("start with one suspended: %v", err)
	}
	// Now two running and one suspended: resuming it would make three.
	if _, err := l.Resume(context.Background(), "alice", a.ID); !errors.Is(err, ErrAtCap) {
		t.Errorf("resume at the cap: %v", err)
	}
	if got := l.List("alice"); len(got) != 3 {
		t.Errorf("listed %d", len(got))
	}
}

// Two starts at once can't both get under the cap: the first holds its place while
// its container starts.
func TestConcurrentStartsRespectTheCap(t *testing.T) {
	l, be, _, _ := limitedLauncher(t, Grant{Cap: 1})
	def, _ := ideServer(t, 200)
	be.startHold = make(chan struct{})
	first := make(chan error, 1)
	go func() { _, err := l.Start(context.Background(), alice, def, ""); first <- err }()
	for deadline := time.Now().Add(5 * time.Second); ; {
		l.mu.Lock()
		n := l.starting["alice"]
		l.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first start never held a place under the cap")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := l.Start(context.Background(), alice, def, ""); !errors.Is(err, ErrAtCap) {
		t.Errorf("second start while the first runs: %v", err)
	}
	close(be.startHold)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if l.starting["alice"] != 0 {
		t.Errorf("place still held: %d", l.starting["alice"])
	}
}

// A failed start gives its place back.
func TestFailedStartFreesItsPlace(t *testing.T) {
	l, be, _, _ := limitedLauncher(t, Grant{Cap: 1})
	def, _ := ideServer(t, 200)
	be.startErr = errors.New("daemon busy")
	if _, err := l.Start(context.Background(), alice, def, ""); err == nil {
		t.Fatal("started")
	}
	be.startErr = nil
	if _, err := l.Start(context.Background(), alice, def, ""); err != nil {
		t.Errorf("start after a failed one: %v", err)
	}
}

// A suspended session resumes under the cap even if its profile is no longer granted
// (D8).
func TestResumeAfterTheProfileWasTakenAway(t *testing.T) {
	l, _, _, pol := limitedLauncher(t, Grant{Limited: true, Profiles: []Profile{small, large}, Cap: 2})
	def, _ := ideServer(t, 200)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, err := l.Start(context.Background(), alice, def, "large")
	if err != nil {
		t.Fatal(err)
	}
	l.Suspend(context.Background(), "alice", s.ID)
	pol.grants["alice"] = Grant{Limited: true, Profiles: []Profile{small}, Cap: 2}
	if _, err := l.Resume(context.Background(), "alice", s.ID); err != nil {
		t.Errorf("resume: %v", err)
	}
}
