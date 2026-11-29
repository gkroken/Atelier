package db

import (
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
)

func TestEventsWrite(t *testing.T) {
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	e := NewEvents(pool)
	at := time.Now().Truncate(time.Microsecond)
	err := e.Write(ctx(t), []audit.Event{
		{At: at, Kind: audit.SignIn, Account: "alice", Addr: "10.1.2.3", Detail: map[string]string{"method": "oidc"}},
		{At: at, Kind: audit.SignInRefused, Account: "mallory", Addr: "::ffff:192.0.2.7"},
		{At: at, Kind: audit.SessionQuit, Account: "alice", Session: "abcdefghijklmnopqrstuvwxyz", Addr: "not an ip"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx(t), `SELECT kind, coalesce(account, ''), coalesce(session, ''), coalesce(host(addr), ''), detail->>'method', at FROM events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ kind, account, session, addr string }
	var got []row
	for rows.Next() {
		var r row
		var method *string
		var when time.Time
		if err := rows.Scan(&r.kind, &r.account, &r.session, &r.addr, &method, &when); err != nil {
			t.Fatal(err)
		}
		if !when.Equal(at) {
			t.Errorf("at %v, want %v", when, at)
		}
		if r.kind == audit.SignIn && (method == nil || *method != "oidc") {
			t.Errorf("detail lost: %v", method)
		}
		got = append(got, r)
	}
	want := []row{
		{audit.SignIn, "alice", "", "10.1.2.3"},
		{audit.SignInRefused, "mallory", "", "192.0.2.7"}, // IPv4-mapped stored as IPv4
		{audit.SessionQuit, "alice", "abcdefghijklmnopqrstuvwxyz", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Retention (the user's Q3): old ended sessions and old events go; live and
// suspended sessions stay however old, and so does recent history.
func TestPrune(t *testing.T) {
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	c := ctx(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(c, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO accounts (name, uid) VALUES ('alice', 3000000000)`)
	old := time.Now().Add(-500 * 24 * time.Hour)
	recent := time.Now().Add(-10 * 24 * time.Hour)
	ins := func(id, state string, created time.Time, ended any, reason any) {
		cid := any(nil)
		img := any(nil)
		if state == "running" || state == "suspended" {
			cid, img = "c-"+id, "sha256:x"
		}
		exec(`INSERT INTO sessions (id, account, uid, ide, image, image_digest, container_id, state, created_at, ended_at, end_reason)
			VALUES ($1, 'alice', 3000000000, 'rstudio', 'img', $2, $3, $4, $5, $6, $7)`, id, img, cid, state, created, ended, reason)
	}
	ins("aaaaaaaaaaaaaaaaaaaaaaaaaa", "ended", old, old, "quit")    // goes
	ins("bbbbbbbbbbbbbbbbbbbbbbbbbb", "ended", old, recent, "quit") // ended recently: stays
	ins("cccccccccccccccccccccccccc", "running", old, nil, nil)     // live, old: stays
	ins("dddddddddddddddddddddddddd", "suspended", old, nil, nil)   // suspended, old: stays
	for i := range 12000 {                                          // more than one prune batch
		exec(`INSERT INTO events (at, kind) VALUES ($1, 'signin')`, old.Add(time.Duration(i)*time.Second))
	}
	exec(`INSERT INTO events (at, kind) VALUES ($1, 'signin')`, recent)

	s, e, err := Prune(c, pool, 400*24*time.Hour)
	if err != nil || s != 1 || e != 12000 {
		t.Fatalf("Prune = %d sessions, %d events, %v; want 1, 12000", s, e, err)
	}
	var ids []string
	rows, _ := pool.Query(c, `SELECT id FROM sessions ORDER BY id`)
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id[:1])
	}
	if len(ids) != 3 || ids[0] != "b" || ids[1] != "c" || ids[2] != "d" {
		t.Errorf("sessions left %v, want b c d", ids)
	}
	var n int
	pool.QueryRow(c, `SELECT count(*) FROM events`).Scan(&n)
	if n != 1 {
		t.Errorf("%d events left, want 1", n)
	}
}

// A session's events come back newest first (ties in insertion order, newest first),
// only that session's, at most limit, with actor and detail; never the address.
func TestEventsForSession(t *testing.T) {
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	e := NewEvents(pool)
	const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	t0 := time.Now().Truncate(time.Microsecond)
	err := e.Write(ctx(t), []audit.Event{
		{At: t0, Kind: audit.SessionStart, Account: "alice", Session: a, Addr: "10.0.0.1", Detail: map[string]string{"image": "r:1"}},
		{At: t0.Add(time.Minute), Kind: audit.SessionStart, Account: "bob", Session: b},
		{At: t0.Add(2 * time.Minute), Kind: audit.SessionSuspend, Account: "alice", Actor: "knut", Session: a, Detail: map[string]string{"by": "admin"}},
		{At: t0.Add(2 * time.Minute), Kind: audit.SessionResume, Account: "alice", Session: a},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.ForSession(ctx(t), a, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Kind != audit.SessionResume || got[1].Kind != audit.SessionSuspend || got[2].Kind != audit.SessionStart {
		t.Fatalf("got %+v", got)
	}
	if got[1].Actor != "knut" || got[1].Detail["by"] != "admin" || got[2].Detail["image"] != "r:1" || got[2].Addr != "" ||
		!got[2].At.Equal(t0) || got[0].Account != "alice" || got[0].Session != a {
		t.Errorf("fields: %+v", got)
	}
	if got, _ := e.ForSession(ctx(t), a, 1); len(got) != 1 || got[0].Kind != audit.SessionResume {
		t.Errorf("limit 1: %+v", got)
	}
	if got, err := e.ForSession(ctx(t), "cccccccccccccccccccccccccc", 10); err != nil || len(got) != 0 {
		t.Errorf("no events: %+v %v", got, err)
	}
}

// An image's events come back newest first, only the catalogue's for that image name
// (whatever its reference was), at most limit, with actor and detail; a session's
// event that mentions the image isn't one of them.
func TestEventsForImage(t *testing.T) {
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	e := NewEvents(pool)
	t0 := time.Now().Truncate(time.Microsecond)
	err := e.Write(ctx(t), []audit.Event{
		{At: t0, Kind: audit.ImagePullStart, Detail: map[string]string{"image": "r", "reference": "reg/r:1", "why": "published"}},
		{At: t0.Add(time.Minute), Kind: audit.ImagePullFailed, Detail: map[string]string{"image": "r", "reference": "reg/r:1", "error": "manifest unknown"}},
		{At: t0.Add(2 * time.Minute), Kind: audit.ImagePullRetry, Actor: "knut", Detail: map[string]string{"image": "r", "reference": "reg/r:1"}},
		{At: t0.Add(3 * time.Minute), Kind: audit.ImageReady, Detail: map[string]string{"image": "r", "reference": "reg/r:2", "digest": "sha256:d"}},
		{At: t0.Add(4 * time.Minute), Kind: audit.ImageReady, Detail: map[string]string{"image": "py", "reference": "reg/py:1"}},
		{At: t0.Add(5 * time.Minute), Kind: audit.SessionStart, Account: "alice", Session: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Detail: map[string]string{"image": "r"}},
		{At: t0.Add(6 * time.Minute), Kind: audit.SignIn, Account: "alice", Detail: map[string]string{"image": "r"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.ForImage(ctx(t), "r", 10)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, ev := range got {
		kinds = append(kinds, ev.Kind)
	}
	if want := []string{audit.ImageReady, audit.ImagePullRetry, audit.ImagePullFailed, audit.ImagePullStart}; strings.Join(kinds, " ") != strings.Join(want, " ") {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	if got[0].Detail["reference"] != "reg/r:2" || got[1].Actor != "knut" || got[2].Detail["error"] != "manifest unknown" || !got[3].At.Equal(t0) {
		t.Errorf("fields: %+v", got)
	}
	if got, _ := e.ForImage(ctx(t), "r", 1); len(got) != 1 || got[0].Kind != audit.ImageReady {
		t.Errorf("limit 1: %+v", got)
	}
	if got, err := e.ForImage(ctx(t), "nope", 10); err != nil || len(got) != 0 {
		t.Errorf("no events: %+v %v", got, err)
	}
}
