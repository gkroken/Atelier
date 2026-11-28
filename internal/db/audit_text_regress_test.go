package db

import (
	"context"
	"github.com/gkroken/Atelier/internal/audit"
	"log/slog"
	"testing"
	"time"
)

// The Event contract explicitly allows the typed name of a refused sign-in.
// One unrepresentable field must not erase the ordinary events next to it.
func TestReviewerAuditTextCannotDiscardNeighboringEvents(t *testing.T) {
	for _, tc := range []struct {
		name, account string
		detail        map[string]string
	}{
		{"NUL in account", "typed\x00name", nil},
		{"invalid UTF8 account", string([]byte{'n', 0xff, 'm'}), nil},
		{"NUL in detail", "typed-name", map[string]string{"reason": "bad\x00value"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := loginsStore(t) // migrated isolated database
			events := NewEvents(sink.pool)
			if err := events.Write(ctx(t), []audit.Event{{At: time.Now(), Kind: audit.SignIn, Account: "allow-control"}}); err != nil {
				t.Fatal(err)
			}
			a := audit.NewAsync(events, 10, slog.New(slog.DiscardHandler))
			a.Record(audit.Event{Kind: audit.SignIn, Account: "ordinary-before"})
			a.Record(audit.Event{Kind: audit.SignInRefused, Account: tc.account, Detail: tc.detail})
			a.Record(audit.Event{Kind: audit.SignOut, Account: "ordinary-after"})
			c, cancel := context.WithCancel(context.Background())
			cancel()
			a.Run(c)
			var count int
			if err := sink.pool.QueryRow(ctx(t), `SELECT count(*) FROM events`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count < 3 {
				t.Fatalf("valid audit neighbors lost: %d rows, want at least 3 including the allow control", count)
			}
		})
	}
}
