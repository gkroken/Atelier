package launcher

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Store is where sessions outlive the process (spine #3): every state change of a
// session is written there, and on startup Reconcile compares it with the containers
// the backend still has. internal/db implements it on PostgreSQL; the launcher never
// sees SQL (as it never sees Docker, ADR-0003).
//
// Writes are ordered so a crash at any point leaves something Reconcile can settle:
// the row exists before the container is created, and is ended only after the
// container is gone.
type Store interface {
	// Begin records a session about to be created, state "starting", and records
	// its owner's account (name and ID) as seen now.
	Begin(ctx context.Context, r Record) error
	// Started records that the session's container runs and its IDE answered: state
	// "running", with the container and the image it was created from.
	Started(ctx context.Context, id, containerID, imageID string) error
	// Stopping records that a quit has begun, from running or suspended; Unstop undoes
	// it, back to the state it came from, when the container couldn't be removed.
	Stopping(ctx context.Context, id string) error
	Unstop(ctx context.Context, id, back string) error
	// Suspended records that the session's container is stopped and kept (ADR-0010),
	// and by whom (SuspendedBy*; empty: not known); Resumed that it runs again. Resumed also accepts a running row: a suspend whose
	// write failed leaves one, and Resume must not be stuck on it (atelier-0740cf8-F1).
	Suspended(ctx context.Context, id, by string) error
	Resumed(ctx context.Context, id string) error
	// Rename sets a live session's name ("" clears it).
	Rename(ctx context.Context, id, name string) error
	// KeepRunning sets a live session's Keep running time (zero: off).
	KeepRunning(ctx context.Context, id string, until time.Time) error
	// End records that the session is over, and why (one of the End* reasons), with
	// the administrator's message to its owner (EndAdmin only; empty: none).
	End(ctx context.Context, id, reason, message string) error
	// Notices returns account's sessions an administrator ended after since and whose
	// notice the account hasn't dismissed, newest first; DismissNotice dismisses one,
	// only if it is account's own (otherwise it does nothing).
	Notices(ctx context.Context, account string, since time.Time) ([]Notice, error)
	DismissNotice(ctx context.Context, account, id string) error
	// Live returns every session not yet ended, oldest first.
	Live(ctx context.Context) ([]Record, error)
}

// Notice is a session an administrator ended, as its owner is told (ui-spec §5.2).
type Notice struct {
	ID      string
	Name    string // as the user named it; empty: none
	IDE     string // ide.Definition name
	Ended   time.Time
	Message string // from the administrator; empty: none
}

// Why a session ended (sessions.end_reason).
const (
	EndQuit   = "quit"   // its owner quit it
	EndAdmin  = "admin"  // an administrator terminated it
	EndFailed = "failed" // it didn't start, or its container was gone after a restart
	EndOrphan = "orphan" // its container was found in a state Atelier can't resume
)

// Session states as stored (sessions.state).
const (
	StateStarting  = "starting"
	StateRunning   = "running"
	StateSuspended = "suspended"
	StateStopping  = "stopping"
)

// Record is a session as stored.
type Record struct {
	ID          string
	Owner       string // account name
	UID         int    // the account ID it runs as, fixed at start
	IDE         string // ide.Definition name
	Image       string // as configured
	ImageID     string // what ran; empty until started
	ContainerID string // empty until started
	State       string
	Created     time.Time
	Since       time.Time // when it entered State (as Live reads it)
	Name        string    // as the user named it; empty: none
	Folder      string    // relative to the home; empty: the home
	SuspendedBy string    // while suspended: SuspendedBy*, or empty if not known
	KeepUntil   time.Time // Keep running until then; zero: off
	// The profile it was started with and its limits; empty and zero without limits.
	Profile string
	CPUs    int
	Memory  int64
}

// MemStore is a Store that keeps nothing across restarts: for tests, and for code
// that builds a Launcher without a database. It enforces the same state transitions
// as the PostgreSQL store.
type MemStore struct {
	mu   sync.Mutex
	recs map[string]*Record
	// Ended records the reason each ended session ended, by ID.
	ended   map[string]string
	notices map[string]*memNotice // admin-ended sessions, by ID

	// Fail, when set, is returned by every call, as from an unreachable database.
	Fail error
}

// NewMemStore returns an empty MemStore.
func NewMemStore() *MemStore {
	return &MemStore{recs: map[string]*Record{}, ended: map[string]string{}, notices: map[string]*memNotice{}}
}

func (m *MemStore) Begin(_ context.Context, r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return m.Fail
	}
	if _, ok := m.recs[r.ID]; ok {
		return fmt.Errorf("session %s: already recorded", r.ID)
	}
	r.State, r.Since = StateStarting, time.Now()
	m.recs[r.ID] = &r
	return nil
}

// move changes a live session's state, if it is in from.
func (m *MemStore) move(id, from, to string, set func(*Record)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return m.Fail
	}
	r, ok := m.recs[id]
	if !ok || r.State != from {
		return fmt.Errorf("session %s: not %s", id, from)
	}
	r.State, r.Since = to, time.Now()
	if set != nil {
		set(r)
	}
	return nil
}

func (m *MemStore) Started(_ context.Context, id, containerID, imageID string) error {
	return m.move(id, StateStarting, StateRunning, func(r *Record) { r.ContainerID, r.ImageID = containerID, imageID })
}
func (m *MemStore) Stopping(_ context.Context, id string) error {
	if err := m.move(id, StateRunning, StateStopping, nil); err == nil {
		return nil
	}
	return m.move(id, StateSuspended, StateStopping, nil)
}
func (m *MemStore) Unstop(_ context.Context, id, back string) error {
	if back != StateRunning && back != StateSuspended {
		return fmt.Errorf("session %s: can't go back to %q", id, back)
	}
	return m.move(id, StateStopping, back, nil)
}

func (m *MemStore) Suspended(_ context.Context, id, by string) error {
	return m.move(id, StateRunning, StateSuspended, func(r *Record) { r.SuspendedBy = by })
}
func (m *MemStore) Rename(_ context.Context, id, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return m.Fail
	}
	r, ok := m.recs[id]
	if !ok {
		return fmt.Errorf("session %s: not live", id)
	}
	r.Name = name
	return nil
}
func (m *MemStore) KeepRunning(_ context.Context, id string, until time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return m.Fail
	}
	r, ok := m.recs[id]
	if !ok {
		return fmt.Errorf("session %s: not live", id)
	}
	r.KeepUntil = until
	return nil
}
func (m *MemStore) Resumed(_ context.Context, id string) error {
	if err := m.move(id, StateSuspended, StateRunning, func(r *Record) { r.SuspendedBy = "" }); err == nil {
		return nil
	}
	return m.move(id, StateRunning, StateRunning, nil)
}

type memNotice struct {
	Notice
	owner     string
	dismissed bool
}

func (m *MemStore) End(_ context.Context, id, reason, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return m.Fail
	}
	r, ok := m.recs[id]
	if !ok {
		return fmt.Errorf("session %s: not live", id)
	}
	if message != "" && reason != EndAdmin {
		return fmt.Errorf("session %s: a message only goes with an administrator's end", id)
	}
	delete(m.recs, id)
	m.ended[id] = reason
	if reason == EndAdmin {
		m.notices[id] = &memNotice{Notice: Notice{ID: id, Name: r.Name, IDE: r.IDE, Ended: time.Now(), Message: message}, owner: r.Owner}
	}
	return nil
}

func (m *MemStore) Notices(_ context.Context, account string, since time.Time) ([]Notice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return nil, m.Fail
	}
	var out []Notice
	for _, n := range m.notices {
		if n.owner == account && !n.dismissed && n.Ended.After(since) {
			out = append(out, n.Notice)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ended.After(out[j].Ended) })
	return out, nil
}

func (m *MemStore) DismissNotice(_ context.Context, account, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return m.Fail
	}
	if n := m.notices[id]; n != nil && n.owner == account {
		n.dismissed = true
	}
	return nil
}

func (m *MemStore) Live(context.Context) ([]Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return nil, m.Fail
	}
	out := make([]Record, 0, len(m.recs))
	for _, r := range m.recs {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

// EndReason reports why a session ended, or "" if it hasn't.
func (m *MemStore) EndReason(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ended[id]
}
