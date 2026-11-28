package db

import (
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
