package launcher

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/audit"
)

// outputBackend is fakeBackend with a container log.
type outputBackend struct {
	*fakeBackend
	log []byte
}

func (o *outputBackend) Output(_ context.Context, _ string, _ int) ([]byte, error) { return o.log, nil }

// Off unless admin.showSessionOutput; then for administrators only (deny cases), and
// every read is recorded with the admin's name.
func TestAdminOutput(t *testing.T) {
	l, _, fb, _, rec, aliceID, _ := adminLauncher(t)
	ob := &outputBackend{fakeBackend: fb, log: []byte("\x1b[32mlistening\x1b[0m on 8787\nsecret=hunter2\n")}
	l.be = ob
	ctx := context.Background()
	if _, err := l.AdminOutput(ctx, "knut", aliceID); !errors.Is(err, ErrOutputOff) {
		t.Fatalf("with the setting off: %v", err)
	}
	l.opts.ShowOutput = true
	for _, who := range []string{"alice", "bob", ""} {
		if got, err := l.AdminOutput(ctx, who, aliceID); !errors.Is(err, ErrForbidden) || got != nil {
			t.Errorf("%q read alice's output: %q %v", who, got, err)
		}
	}
	got, err := l.AdminOutput(ctx, "knut", aliceID)
	if err != nil || strings.Join(got, "|") != "listening on 8787|secret=hunter2" {
		t.Fatalf("knut: %q %v", got, err)
	}
	n := 0
	for _, e := range rec.all() {
		if e.Kind == audit.SessionOutputViewed {
			n++
			if e.Actor != "knut" || e.Account != "alice" || e.Session != aliceID {
				t.Errorf("event %+v", e)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d output_viewed events, want 1 (denied reads record none)", n)
	}
	if _, err := l.AdminOutput(ctx, "knut", "nosuchsession"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown session: %v", err)
	}
}

func TestCleanOutput(t *testing.T) {
	long := strings.Repeat("x", outputLineMax+10)
	var many []string
	for i := range 60 {
		many = append(many, strings.Repeat("l", i+1))
	}
	for _, c := range []struct {
		in   string
		max  int
		want []string
	}{
		{"", 50, nil},
		{"\n\n", 50, nil},
		{"a\nb\n", 50, []string{"a", "b"}},
		{"\x1b[1;31mred\x1b[0m and \x1b]0;title\x07plain", 50, []string{"red and plain"}},
		{"progress 10%\rprogress 100%\r\n", 50, []string{"progress 100%"}},
		{"tab\tkept, bell\a and \x00nul gone, C1 \u0085 gone", 50, []string{"tab\tkept, bell and nul gone, C1  gone"}},
		{"bad \xff byte", 50, []string{"bad � byte"}},
		{long, 50, []string{strings.Repeat("x", outputLineMax) + "…"}},
		{strings.Join(many, "\n"), 50, many[10:]},
		{"\x1b[", 50, []string{""}},
	} {
		if got := CleanOutput([]byte(c.in), c.max); strings.Join(got, "\n") != strings.Join(c.want, "\n") || len(got) != len(c.want) {
			t.Errorf("CleanOutput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
