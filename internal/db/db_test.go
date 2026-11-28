package db

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// freshDB gives the test a new, empty database on the server ATELIER_TEST_DATABASE_URL
// names (scripts/db-test.sh starts a throwaway one), dropped afterwards.
func freshDB(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	admin := os.Getenv("ATELIER_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("ATELIER_TEST_DATABASE_URL not set (scripts/db-test.sh sets it)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root, err := Open(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	rand.Read(b)
	name := "atelier_test_" + hex.EncodeToString(b)
	if _, err := root.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		root.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		root.Close()
	})
	return pool, u.String()
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}

func versions(t *testing.T, pool *pgxpool.Pool) []int {
	t.Helper()
	rows, err := pool.Query(ctx(t), `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	var vs []int
	for rows.Next() {
		var v int
		rows.Scan(&v)
		vs = append(vs, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return vs
}

func TestLoadEmbedded(t *testing.T) {
	ms, err := load(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if ms[0].version != 1 || !strings.Contains(ms[0].sql, "CREATE TABLE sessions") {
		t.Fatalf("first migration: %+v", ms[0].name)
	}
}

func TestLoadRefusesBadSets(t *testing.T) {
	f := func(names ...string) fstest.MapFS {
		m := fstest.MapFS{}
		for _, n := range names {
			m["migrations/"+n] = &fstest.MapFile{Data: []byte("SELECT 1;")}
		}
		return m
	}
	for name, fsys := range map[string]fstest.MapFS{
		"none":         f(),
		"gap":          f("0001_a.sql", "0003_c.sql"),
		"not from one": f("0002_b.sql"),
		"duplicate":    f("0001_a.sql", "0001_b.sql"),
		"bad name":     f("0001_a.sql", "2_b.sql"),
		"uppercase":    f("0001_A.sql"),
		"not sql":      f("0001_a.txt"),
	} {
		if _, err := load(fsys); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	if ms, err := load(f("0001_a.sql", "0002_b_c.sql")); err != nil || len(ms) != 2 {
		t.Errorf("good set: %v, %d", err, len(ms))
	}
}

func TestMigrateFromEmpty(t *testing.T) {
	pool, _ := freshDB(t)
	ms, _ := load(embedded)
	n, err := Migrate(ctx(t), pool)
	if err != nil || n != len(ms) {
		t.Fatalf("Migrate = %d, %v; want %d", n, err, len(ms))
	}
	for _, table := range []string{"accounts", "sessions", "image_pulls", "logins", "login_cookies", "events"} {
		var ok bool
		if err := pool.QueryRow(ctx(t), `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&ok); err != nil || !ok {
			t.Errorf("table %s missing (%v)", table, err)
		}
	}
	// Again: nothing to do.
	if n, err := Migrate(ctx(t), pool); err != nil || n != 0 {
		t.Fatalf("second Migrate = %d, %v", n, err)
	}
}

func TestMigrateConcurrently(t *testing.T) {
	pool, u := freshDB(t)
	const procs = 6
	var wg sync.WaitGroup
	total := make([]int, procs)
	errs := make([]error, procs)
	for i := range procs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Each its own pool, as separate Atelier processes would be.
			p, err := Open(ctx(t), u)
			if err != nil {
				errs[i] = err
				return
			}
			defer p.Close()
			total[i], errs[i] = Migrate(ctx(t), p)
		}()
	}
	wg.Wait()
	sum := 0
	for i := range procs {
		if errs[i] != nil {
			t.Fatalf("process %d: %v", i, errs[i])
		}
		sum += total[i]
	}
	ms, _ := load(embedded)
	if sum != len(ms) {
		t.Errorf("applied %d migrations in all, want %d (each once)", sum, len(ms))
	}
	if vs := versions(t, pool); len(vs) != len(ms) {
		t.Errorf("versions %v", vs)
	}
}

func TestMigrateRefusesANewerDatabase(t *testing.T) {
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	ms, _ := load(embedded)
	if _, err := pool.Exec(ctx(t), `INSERT INTO schema_migrations (version) VALUES ($1)`, len(ms)+1); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx(t), pool); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("Migrate = %v, want ErrNewerSchema", err)
	}
}

func TestMigrateRefusesAGap(t *testing.T) {
	pool, _ := freshDB(t)
	two := []migration{{1, "0001_a.sql", "CREATE TABLE a (x int);"}, {2, "0002_b.sql", "CREATE TABLE b (x int);"}, {3, "0003_c.sql", "CREATE TABLE c (x int);"}}
	if _, err := migrate(ctx(t), pool, two[:2]); err != nil {
		t.Fatal(err)
	}
	pool.Exec(ctx(t), `DELETE FROM schema_migrations WHERE version = 1`)
	if _, err := migrate(ctx(t), pool, two); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("migrate = %v, want a missing-version error", err)
	}
	var ok bool
	pool.QueryRow(ctx(t), `SELECT to_regclass('c') IS NULL`).Scan(&ok)
	if !ok {
		t.Error("ran a migration past the gap")
	}
}

func TestFailedMigrationLeavesNoTrace(t *testing.T) {
	pool, _ := freshDB(t)
	ms := []migration{
		{1, "0001_a.sql", "CREATE TABLE a (x int);"},
		{2, "0002_b.sql", "CREATE TABLE b (x int); INSERT INTO a VALUES ('not a number');"},
	}
	n, err := migrate(ctx(t), pool, ms)
	if err == nil || n != 1 || !strings.Contains(err.Error(), "0002_b.sql") {
		t.Fatalf("migrate = %d, %v; want 1 applied and an error naming 0002", n, err)
	}
	if vs := versions(t, pool); len(vs) != 1 || vs[0] != 1 {
		t.Errorf("versions %v, want [1]", vs)
	}
	var gone bool
	pool.QueryRow(ctx(t), `SELECT to_regclass('b') IS NULL`).Scan(&gone)
	if !gone {
		t.Error("table b from the failed migration exists")
	}
	// Fixed, it applies.
	ms[1].sql = "CREATE TABLE b (x int);"
	if n, err := migrate(ctx(t), pool, ms); err != nil || n != 1 {
		t.Fatalf("after the fix: %d, %v", n, err)
	}
}

// The schema's own checks: what account.Resolve and session.NewID would refuse, the
// database refuses too.
func TestSchemaChecks(t *testing.T) {
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) error {
		_, err := pool.Exec(ctx(t), q, args...)
		return err
	}
	const id = "abcdefghijklmnopqrstuvwxyz"
	session := func(sid string, uid int64, state string, ended any, reason any) error {
		return exec(`INSERT INTO sessions (id, account, uid, ide, image, image_digest, container_id, profile, cpus, memory_bytes, state, ended_at, end_reason)
			VALUES ($1, 'alice', $2, 'rstudio', 'img', 'sha256:x', 'c-' || $1, 'small', 1, 1073741824, $3, $4, $5)`, sid, uid, state, ended, reason)
	}
	good := []struct {
		name string
		err  error
	}{
		{"account with a uid above 2^31 (SSSD)", exec(`INSERT INTO accounts (name, uid) VALUES ('alice', 3000000000)`)},
		{"live session", session(id, 3000000000, "running", nil, nil)},
		{"ended session", session("bbcdefghijklmnopqrstuvwxyz", 3000000000, "ended", time.Now(), "quit")},
	}
	for _, g := range good {
		if g.err != nil {
			t.Errorf("%s: %v", g.name, g.err)
		}
	}
	bad := map[string]error{
		"uid below 1000":         exec(`INSERT INTO accounts (name, uid) VALUES ('b', 999)`),
		"uid nobody":             exec(`INSERT INTO accounts (name, uid) VALUES ('c', 65534)`),
		"uid nogroup":            exec(`INSERT INTO accounts (name, uid) VALUES ('d', 65535)`),
		"uid -1 as unsigned":     exec(`INSERT INTO accounts (name, uid) VALUES ('e', 4294967295)`),
		"uid -2 as unsigned":     exec(`INSERT INTO accounts (name, uid) VALUES ('f', 4294967294)`),
		"uid past uid_t":         exec(`INSERT INTO accounts (name, uid) VALUES ('g', 4294967296)`),
		"session id shape":       session("ABCDEFGHIJKLMNOPQRSTUVWXYZ", 3000000000, "running", nil, nil),
		"session id length":      session("abc", 3000000000, "running", nil, nil),
		"session of no account":  exec(`INSERT INTO sessions (id, account, uid, ide, image, image_digest, profile, cpus, memory_bytes, state) VALUES ('cbcdefghijklmnopqrstuvwxyz', 'nobody-here', 3000000000, 'r', 'i', 'd', 'p', 1, 1, 'running')`),
		"session uid nobody":     session("dbcdefghijklmnopqrstuvwxyz", 65534, "running", nil, nil),
		"unknown state":          session("ebcdefghijklmnopqrstuvwxyz", 3000000000, "paused", nil, nil),
		"ended without a time":   session("fbcdefghijklmnopqrstuvwxyz", 3000000000, "ended", nil, "quit"),
		"ended without a reason": session("gbcdefghijklmnopqrstuvwxyz", 3000000000, "ended", time.Now(), nil),
		"live with an end time":  session("hbcdefghijklmnopqrstuvwxyz", 3000000000, "running", time.Now(), nil),
		"unknown end reason":     session("ibcdefghijklmnopqrstuvwxyz", 3000000000, "ended", time.Now(), "bored"),
		"zero cpus":              exec(`INSERT INTO sessions (id, account, uid, ide, image, image_digest, profile, cpus, memory_bytes, state) VALUES ('jbcdefghijklmnopqrstuvwxyz', 'alice', 3000000000, 'r', 'i', 'd', 'p', 0, 1, 'running')`),
		"login hash length":      exec(`INSERT INTO logins (main_hash, account, uid, method) VALUES ('\x00', 'alice', 3000000000, 'password')`),
		"login uid nobody":       exec(`INSERT INTO logins (main_hash, account, uid, method) VALUES (decode(repeat('33', 32), 'hex'), 'alice', 65534, 'oidc')`),
		"login without a uid":    exec(`INSERT INTO logins (main_hash, account, method) VALUES (decode(repeat('44', 32), 'hex'), 'alice', 'oidc')`),
		"login method":           exec(`INSERT INTO logins (main_hash, account, uid, method) VALUES (decode(repeat('00', 32), 'hex'), 'alice', 3000000000, 'kerberos')`),
	}
	for name, err := range bad {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A login's sessions-host cookies go with it.
	if err := exec(`INSERT INTO logins (main_hash, account, uid, method) VALUES (decode(repeat('11', 32), 'hex'), 'alice', 3000000000, 'oidc')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO login_cookies (hash, login) VALUES (decode(repeat('22', 32), 'hex'), decode(repeat('11', 32), 'hex'))`); err != nil {
		t.Fatal(err)
	}
	exec(`DELETE FROM logins`)
	var n int
	pool.QueryRow(ctx(t), `SELECT count(*) FROM login_cookies`).Scan(&n)
	if n != 0 {
		t.Errorf("%d login cookies outlived their login", n)
	}
}

func TestDescribeNeverPrintsTheURL(t *testing.T) {
	for url, want := range map[string]string{
		"postgres:///atelier?host=/var/run/postgresql&user=atelier":          "user=atelier host=/var/run/postgresql port=5432 database=atelier",
		"postgres://svc@db.example.org:6543/atelier?application_name=MARKER": "user=svc host=db.example.org port=6543 database=atelier",
		// Config refuses passwords; Describe still wouldn't print one.
		"postgres://svc:MARKER@db.example.org/atelier": "user=svc host=db.example.org port=5432 database=atelier",
		"not a url MARKER": "an unparseable database URL",
	} {
		got := Describe(url)
		if got != want {
			t.Errorf("Describe(%q) = %q, want %q", url, got, want)
		}
		if strings.Contains(got, "MARKER") {
			t.Errorf("Describe(%q) prints part of the URL: %q", url, got)
		}
	}
}

// Open takes only the URL form: pgx would read anything else as keyword=value
// settings, password= included (atelier-73ecfeb-F1).
func TestOpenRefusesKeywordSettings(t *testing.T) {
	for _, s := range []string{
		"Postgres://127.0.0.1:1/atelier?x=1 password=MARKER",
		"host=127.0.0.1 port=1 password=MARKER",
		"",
	} {
		pool, err := Open(context.Background(), s)
		if err == nil {
			pool.Close()
			t.Errorf("Open(%q) succeeded", s)
			continue
		}
		if !strings.Contains(err.Error(), "want a URL starting postgres://") || strings.Contains(err.Error(), "MARKER") {
			t.Errorf("Open(%q) = %v", s, err)
		}
	}
}
