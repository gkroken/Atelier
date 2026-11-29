package db

import (
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/launcher"
)

func sessionsStore(t *testing.T) *Sessions {
	t.Helper()
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	return NewSessions(pool)
}

const sid = "abcdefghijklmnopqrstuvwxyz"

func rec(id string) launcher.Record {
	return launcher.Record{ID: id, Owner: "alice", UID: 3000000000, IDE: "rstudio", Image: "rocker/rstudio:4.5",
		Created: time.Now().Truncate(time.Microsecond)}
}

func TestSessionsLifecycle(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	want := rec(sid)
	if err := s.Begin(c, want); err != nil {
		t.Fatal(err)
	}
	live, err := s.Live(c)
	if err != nil || len(live) != 1 {
		t.Fatalf("Live = %+v, %v", live, err)
	}
	want.State = launcher.StateStarting
	if got := live[0]; got.ID != want.ID || got.Owner != want.Owner || got.UID != want.UID || got.IDE != want.IDE ||
		got.Image != want.Image || got.State != want.State || !got.Created.Equal(want.Created) || got.ContainerID != "" || got.ImageID != "" {
		t.Errorf("Live = %+v\nwant %+v", got, want)
	}
	steps := []struct {
		name string
		do   func() error
		ok   bool
	}{
		{"stopping before running", func() error { return s.Stopping(c, sid) }, false},
		{"resume while starting", func() error { return s.Resumed(c, sid) }, false},
		{"started", func() error { return s.Started(c, sid, "c1", "sha256:img") }, true},
		{"started twice", func() error { return s.Started(c, sid, "c2", "sha256:img") }, false},
		{"unstop while running", func() error { return s.Unstop(c, sid, launcher.StateRunning) }, false},
		// A suspend whose write failed leaves the row running (atelier-0740cf8-F1).
		{"resume while running", func() error { return s.Resumed(c, sid) }, true},
		{"suspended", func() error { return s.Suspended(c, sid, launcher.SuspendedByUser) }, true},
		{"suspended twice", func() error { return s.Suspended(c, sid, launcher.SuspendedByUser) }, false},
		{"resumed", func() error { return s.Resumed(c, sid) }, true},
		{"suspended again", func() error { return s.Suspended(c, sid, launcher.SuspendedByUser) }, true},
		{"stopping from suspended", func() error { return s.Stopping(c, sid) }, true},
		{"back to suspended", func() error { return s.Unstop(c, sid, launcher.StateSuspended) }, true},
		{"resumed after", func() error { return s.Resumed(c, sid) }, true},
		{"stopping", func() error { return s.Stopping(c, sid) }, true},
		{"resume while stopping", func() error { return s.Resumed(c, sid) }, false},
		{"back to an unknown state", func() error { return s.Unstop(c, sid, "ended") }, false},
		{"back to running", func() error { return s.Unstop(c, sid, launcher.StateRunning) }, true},
		{"stopping again", func() error { return s.Stopping(c, sid) }, true},
		{"end", func() error { return s.End(c, sid, launcher.EndQuit, "") }, true},
		{"end twice", func() error { return s.End(c, sid, launcher.EndQuit, "") }, false},
		{"started after end", func() error { return s.Started(c, sid, "c1", "x") }, false},
		{"unknown session", func() error { return s.End(c, "zzzzzzzzzzzzzzzzzzzzzzzzzz", launcher.EndQuit, "") }, false},
	}
	since := live[0].Since
	first := since
	for _, st := range steps {
		if err := st.do(); (err == nil) != st.ok {
			t.Errorf("%s: err = %v, want ok=%v", st.name, err, st.ok)
		}
		// Live reads when the row entered its state: set by each move, never back.
		if live, _ := s.Live(c); len(live) == 1 {
			if live[0].Since.Before(since) || live[0].Since.IsZero() {
				t.Errorf("%s: Since %v went back from %v", st.name, live[0].Since, since)
			}
			since = live[0].Since
		}
	}
	if !since.After(first) {
		t.Errorf("Since never moved on from %v", first)
	}
	if live, _ := s.Live(c); len(live) != 0 {
		t.Errorf("ended session still live: %+v", live)
	}
	var state, reason, container, image string
	if err := s.pool.QueryRow(c, `SELECT state, end_reason, container_id, image_digest FROM sessions WHERE id = $1`, sid).
		Scan(&state, &reason, &container, &image); err != nil {
		t.Fatal(err)
	}
	if state != "ended" || reason != "quit" || container != "c1" || image != "sha256:img" {
		t.Errorf("history row: %s %s %s %s", state, reason, container, image)
	}
}

func TestSessionsRecordTheAccount(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	if err := s.Begin(c, rec(sid)); err != nil {
		t.Fatal(err)
	}
	// The same name with another ID (an SSSD remap): the account follows, the first
	// session keeps the ID it started with.
	r := rec("bbcdefghijklmnopqrstuvwxyz")
	r.UID = 5000
	if err := s.Begin(c, r); err != nil {
		t.Fatal(err)
	}
	var uid int64
	s.pool.QueryRow(c, `SELECT uid FROM accounts WHERE name = 'alice'`).Scan(&uid)
	if uid != 5000 {
		t.Errorf("account uid %d", uid)
	}
	live, _ := s.Live(c)
	if len(live) != 2 || live[0].UID != 3000000000 || live[1].UID != 5000 {
		t.Errorf("live %+v", live)
	}
	// A duplicate ID is refused, and leaves nothing behind.
	if err := s.Begin(c, rec(sid)); err == nil {
		t.Error("duplicate session ID recorded")
	}
}

// What the database refuses for itself (migration 0002): a running row without its
// container, or half a profile.
func TestSessionsSchemaGuards(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	if err := s.Begin(c, rec(sid)); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"running without a container": `UPDATE sessions SET state = 'running' WHERE id = '` + sid + `'`,
		"running without an image":    `UPDATE sessions SET state = 'running', container_id = 'c' WHERE id = '` + sid + `'`,
		"profile without limits":      `UPDATE sessions SET profile = 'small' WHERE id = '` + sid + `'`,
		"limits without a profile":    `UPDATE sessions SET cpus = 1, memory_bytes = 1 WHERE id = '` + sid + `'`,
	} {
		if _, err := s.pool.Exec(c, q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := s.pool.Exec(c, `UPDATE sessions SET profile = 'small', cpus = 2, memory_bytes = 1073741824 WHERE id = '`+sid+`'`); err != nil {
		t.Errorf("a whole profile: %v", err)
	}
}

// A session's profile and the limits it got are stored with it and read back; one
// started without limits has none of the three (sessions_profile_all_or_none).
func TestSessionsKeepTheirProfile(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	limited := rec("profileaaaaaaaaaaaaaaaaaaa")
	limited.Profile, limited.CPUs, limited.Memory = "large", 8, 64<<30
	free := rec("profilebbbbbbbbbbbbbbbbbbb")
	for _, r := range []launcher.Record{limited, free} {
		if err := s.Begin(c, r); err != nil {
			t.Fatal(err)
		}
	}
	live, err := s.Live(c)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]launcher.Record{}
	for _, r := range live {
		got[r.ID] = r
	}
	if r := got[limited.ID]; r.Profile != "large" || r.CPUs != 8 || r.Memory != 64<<30 {
		t.Errorf("limited: %+v", r)
	}
	if r := got[free.ID]; r.Profile != "" || r.CPUs != 0 || r.Memory != 0 {
		t.Errorf("free: %+v", r)
	}
	var nulls int
	if err := s.pool.QueryRow(c, `SELECT count(*) FROM sessions WHERE id = $1 AND profile IS NULL AND cpus IS NULL AND memory_bytes IS NULL`, free.ID).Scan(&nulls); err != nil || nulls != 1 {
		t.Errorf("no-limits row not all NULL: %d %v", nulls, err)
	}
}

// A session keeps its name and, while suspended, who suspended it; resume clears that,
// rename changes the name, and the database refuses an over-long name or an unknown
// reason (migration 0004).
func TestSessionsKeepNameAndSuspendReason(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	r := rec("namedaaaaaaaaaaaaaaaaaaaaa")
	r.Name = "Thesis chapter 3"
	if err := s.Begin(c, r); err != nil {
		t.Fatal(err)
	}
	if err := s.Started(c, r.ID, "cid", "sha256:x"); err != nil {
		t.Fatal(err)
	}
	get := func() launcher.Record {
		t.Helper()
		live, err := s.Live(c)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range live {
			if l.ID == r.ID {
				return l
			}
		}
		t.Fatal("not live")
		return launcher.Record{}
	}
	if g := get(); g.Name != "Thesis chapter 3" || g.SuspendedBy != "" {
		t.Errorf("started: %+v", g)
	}
	if err := s.Suspended(c, r.ID, launcher.SuspendedByIdle); err != nil {
		t.Fatal(err)
	}
	if g := get(); g.SuspendedBy != "idle" {
		t.Errorf("suspended: %+v", g)
	}
	if err := s.Resumed(c, r.ID); err != nil {
		t.Fatal(err)
	}
	if g := get(); g.SuspendedBy != "" {
		t.Errorf("resumed: %+v", g)
	}
	if err := s.Rename(c, r.ID, "Thesis ch. 4"); err != nil {
		t.Fatal(err)
	}
	if g := get(); g.Name != "Thesis ch. 4" {
		t.Errorf("renamed: %+v", g)
	}
	if err := s.Rename(c, r.ID, ""); err != nil {
		t.Fatal(err)
	}
	var null bool
	if err := s.pool.QueryRow(c, `SELECT name IS NULL FROM sessions WHERE id = $1`, r.ID).Scan(&null); err != nil || !null {
		t.Errorf("cleared name not NULL: %v %v", null, err)
	}
	if err := s.Rename(c, r.ID, strings.Repeat("x", 81)); err == nil {
		t.Error("81-character name stored")
	}
	if err := s.Rename(c, "nosuchsessionaaaaaaaaaaaaa", "x"); err == nil {
		t.Error("renamed a session that isn't there")
	}
	if _, err := s.pool.Exec(c, `UPDATE sessions SET suspended_by = 'cron' WHERE id = $1`, r.ID); err == nil {
		t.Error("unknown suspend reason stored")
	}
}

// The folder is kept; none is NULL (migration 0005).
func TestSessionsKeepTheirFolder(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	in, home := rec("folderaaaaaaaaaaaaaaaaaaaa"), rec("folderbbbbbbbbbbbbbbbbbbbb")
	in.Folder = "projects/thesis"
	for _, r := range []launcher.Record{in, home} {
		if err := s.Begin(c, r); err != nil {
			t.Fatal(err)
		}
	}
	live, err := s.Live(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range live {
		if (r.ID == in.ID && r.Folder != "projects/thesis") || (r.ID == home.ID && r.Folder != "") {
			t.Errorf("%+v", r)
		}
	}
	var null bool
	if err := s.pool.QueryRow(c, `SELECT folder IS NULL FROM sessions WHERE id = $1`, home.ID).Scan(&null); err != nil || !null {
		t.Errorf("no folder not NULL: %v %v", null, err)
	}
}

// An administrator's end with a message gives the owner a notice until dismissed or a
// day old; only the owner can dismiss it; a message goes with an admin end only.
func TestNotices(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	ids := []string{"aaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccc"}
	for _, id := range ids {
		r := rec(id)
		r.Name = "Thesis " + id[:1]
		if err := s.Begin(c, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.End(c, ids[0], launcher.EndQuit, "not allowed"); err == nil {
		t.Error("a message with a quit was stored")
	}
	if err := s.End(c, ids[0], launcher.EndAdmin, "Host maintenance tonight"); err != nil {
		t.Fatal(err)
	}
	if err := s.End(c, ids[1], launcher.EndAdmin, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.End(c, ids[2], launcher.EndQuit, ""); err != nil {
		t.Fatal(err)
	}
	ns, err := s.Notices(c, "alice", time.Now().Add(-24*time.Hour))
	if err != nil || len(ns) != 2 {
		t.Fatalf("Notices = %+v, %v (want the two admin ends)", ns, err)
	}
	byID := map[string]launcher.Notice{}
	for _, n := range ns {
		byID[n.ID] = n
	}
	if n := byID[ids[0]]; n.Message != "Host maintenance tonight" || n.Name != "Thesis a" || n.IDE != "rstudio" || time.Since(n.Ended) > time.Minute {
		t.Errorf("notice with a message: %+v", n)
	}
	if n := byID[ids[1]]; n.Message != "" {
		t.Errorf("notice without a message: %+v", n)
	}
	if ns, _ := s.Notices(c, "alice", time.Now().Add(time.Minute)); len(ns) != 0 {
		t.Errorf("older than since, still listed: %+v", ns)
	}
	if ns, _ := s.Notices(c, "bob", time.Now().Add(-24*time.Hour)); len(ns) != 0 {
		t.Errorf("bob sees alice's notices: %+v", ns)
	}
	// Deny: another account's dismiss changes nothing.
	if err := s.DismissNotice(c, "bob", ids[0]); err != nil {
		t.Fatal(err)
	}
	if ns, _ := s.Notices(c, "alice", time.Now().Add(-24*time.Hour)); len(ns) != 2 {
		t.Fatalf("bob's dismiss removed alice's notice: %+v", ns)
	}
	if err := s.DismissNotice(c, "alice", ids[0]); err != nil {
		t.Fatal(err)
	}
	if ns, _ := s.Notices(c, "alice", time.Now().Add(-24*time.Hour)); len(ns) != 1 || ns[0].ID != ids[1] {
		t.Errorf("after dismissing one: %+v", ns)
	}
	if err := s.End(c, "zzzzzzzzzzzzzzzzzzzzzzzzzz", launcher.EndAdmin, strings.Repeat("x", 501)); err == nil {
		t.Error("ending an unknown session worked")
	}
}

// Keep running is stored, read back by Live (so it survives a restart), and cleared.
func TestKeepRunningStored(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	if err := s.Begin(c, rec(sid)); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(7 * 24 * time.Hour).Truncate(time.Second)
	if err := s.KeepRunning(c, sid, until); err != nil {
		t.Fatal(err)
	}
	live, err := s.Live(c)
	if err != nil || len(live) != 1 || !live[0].KeepUntil.Equal(until) {
		t.Fatalf("Live = %+v, %v; want KeepUntil %v", live, err, until)
	}
	if err := s.KeepRunning(c, sid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if live, _ := s.Live(c); len(live) != 1 || !live[0].KeepUntil.IsZero() {
		t.Errorf("after clearing: %+v", live)
	}
	if err := s.KeepRunning(c, "zzzzzzzzzzzzzzzzzzzzzzzzzz", until); err == nil {
		t.Error("an unknown session accepted Keep running")
	}
}

// Every reason the launcher stores passes the database's check (migration 0008 adds
// the idle timer's cap); anything else is refused.
func TestSessionsSuspendReasons(t *testing.T) {
	s := sessionsStore(t)
	c := ctx(t)
	if err := s.Begin(c, rec(sid)); err != nil {
		t.Fatal(err)
	}
	if err := s.Started(c, sid, "c1", "sha256:img"); err != nil {
		t.Fatal(err)
	}
	for _, by := range []string{launcher.SuspendedByUser, launcher.SuspendedByIdle, launcher.SuspendedByIdleProgram, launcher.SuspendedByAdmin} {
		if err := s.Suspended(c, sid, by); err != nil {
			t.Fatalf("suspended by %q: %v", by, err)
		}
		live, err := s.Live(c)
		if err != nil || len(live) != 1 || live[0].SuspendedBy != by {
			t.Fatalf("after a suspend by %q: %+v, %v", by, live, err)
		}
		if err := s.Resumed(c, sid); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Suspended(c, sid, "cron"); err == nil {
		t.Error("an unknown reason was stored")
	}
}
