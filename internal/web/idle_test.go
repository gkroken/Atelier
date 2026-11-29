package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/launcher"
)

// A running session of an IDE the idle timer covers says when it would be suspended:
// on the dashboard row, on the admin details, and the access page names the rule and
// the IDEs it covers. A suspended row says nothing about it.
func TestIdleLines(t *testing.T) {
	e, admin, bob, bobID := adminEnv(t)
	home := bob.do("GET", mainOrigin+"/", nil, nil).Body.String()
	if !strings.Contains(home, `<div class="meta idle">Suspends after 4 h idle</div>`) {
		t.Errorf("the running row doesn't say it suspends when idle: %s", home)
	}
	det := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil).Body.String()
	if !strings.Contains(det, `<dd id="idle">Suspends after 4 h idle</dd>`) {
		t.Errorf("details lack the idle rule: %s", det[strings.Index(det, "<main"):])
	}
	e.front.o.Settings = exampleSettings(t)
	acc := admin.do("GET", mainOrigin+"/admin/access", nil, nil).Body.String()
	if !strings.Contains(acc, `<dd id="idle">Suspends after 4 h idle: Fake`) {
		t.Errorf("access page lacks the idle rule: %s", acc[strings.Index(acc, `id="idle"`)-20:])
	}
	if w := bob.do("POST", mainOrigin+"/suspend", url.Values{"id": {bobID}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("suspend: %d", w.Code)
	}
	if home := bob.do("GET", mainOrigin+"/", nil, nil).Body.String(); strings.Contains(home, "Suspends after") {
		t.Error("a suspended row still says it suspends when idle")
	}
}

// With idleTimeout "never", the access page says nothing is suspended for idling.
func TestIdleNeverOnTheAccessPage(t *testing.T) {
	e, admin, _, _ := adminEnv(t)
	s := exampleSettings(t)
	s.Limits.IdleTimeout = "never"
	e.front.o.Settings = s
	acc := admin.do("GET", mainOrigin+"/admin/access", nil, nil).Body.String()
	if !strings.Contains(acc, `<dd id="idle">Never suspended for being idle`) {
		t.Errorf("access page with the timer off: %s", acc[strings.Index(acc, `id="idle"`)-20:])
	}
}

func TestDurText(t *testing.T) {
	for d, want := range map[time.Duration]string{4 * time.Hour: "4 h", 90 * time.Minute: "90 min", 15 * time.Minute: "15 min", 72 * time.Hour: "3 days", 30 * time.Hour: "30 h"} {
		if got := durText(d); got != want {
			t.Errorf("durText(%v) = %q, want %q", d, got, want)
		}
	}
	if idleText(0) != "" {
		t.Error("idleText(0) isn't empty")
	}
}

func TestUsageText(t *testing.T) {
	for _, c := range []struct {
		u                  launcher.Usage
		cpus               int
		mem                int64
		cpu, span, memText string
	}{
		{launcher.Usage{Cores: 0.4234, Span: 5 * time.Minute, Memory: 1288490189}, 2, 4 << 30, "0.42 of 2 cores", "last 5 min", "1.2 GB of 4 GB"},
		{launcher.Usage{Cores: 0.004, Span: 61 * time.Second, Memory: 300 << 20}, 1, 512 << 20, "0.00 of 1 core", "last 1 min", "300 MB of 512 MB"},
		{launcher.Usage{Memory: 2 << 30}, 0, 0, "", "", "2.0 GB"}, // one reading, no limits
	} {
		cpu, span, mem := usageText(c.u, c.cpus, c.mem)
		if cpu != c.cpu || span != c.span || mem != c.memText {
			t.Errorf("%+v: %q %q %q; want %q %q %q", c.u, cpu, span, mem, c.cpu, c.span, c.memText)
		}
	}
}

// Before the first reading, the details say so rather than showing zeros.
func TestUsageNotMeasuredYet(t *testing.T) {
	_, admin, _, bobID := adminEnv(t)
	det := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil).Body.String()
	if !strings.Contains(det, `<dd id="usage"><span class="muted">Not measured yet`) {
		t.Errorf("details lack the usage line: %s", det[strings.Index(det, "<main"):])
	}
}

// With readings, the details page shows CPU (with its span) and memory; rendered
// through the real template, both branches.
func TestUsageOnTheDetailsPage(t *testing.T) {
	for _, c := range []struct {
		v    detailsView
		want []string
	}{
		{detailsView{adminRow: adminRow{Running: true}, CPUUse: "0.42 of 2 cores", CPUSpan: "last 5 min", MemoryUse: "1.2 GB of 4 GB"},
			[]string{`<dd id="usage">CPU 0.42 of 2 cores <span class="muted">· last 5 min</span><br>Memory 1.2 GB of 4 GB</dd>`}},
		{detailsView{adminRow: adminRow{Running: true}, MemoryUse: "300 MB of 4 GB"},
			[]string{`<dd id="usage">Memory 300 MB of 4 GB</dd>`}},
	} {
		var b strings.Builder
		err := adminSessionPage.Execute(&b, map[string]any{"User": "admin", "Admin": true, "Tab": "sessions", "S": c.v})
		for _, w := range c.want {
			if err != nil || !strings.Contains(b.String(), w) {
				t.Errorf("%v; want %s in:\n%s", err, w, b.String())
			}
		}
	}
}

// Keep running from the row's menu: on, the row and the admin details say until when;
// off again; nobody else can set it; with the option off it isn't offered.
func TestKeepRunningOnTheRow(t *testing.T) {
	e, admin, bob, bobID := adminEnv(t)
	home := bob.do("GET", mainOrigin+"/", nil, nil).Body.String()
	if !strings.Contains(home, `<input type="hidden" name="on" value="1"><button title=`) || !strings.Contains(home, "Keep running for 7 days</button>") {
		t.Fatalf("no Keep running in the menu: %s", rowOf(home, bobID))
	}
	// Deny: alice (an admin, even) can't set bob's.
	if w := admin.do("POST", mainOrigin+"/keep", url.Values{"id": {bobID}, "on": {"1"}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("alice set bob's Keep running: %d", w.Code)
	}
	if s, _ := e.l.Get("bob", bobID); !s.KeepUntil.IsZero() {
		t.Fatalf("alice's request changed it: %v", s.KeepUntil)
	}
	if w := bob.do("POST", mainOrigin+"/keep", url.Values{"id": {bobID}, "on": {"1"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("keep: %d", w.Code)
	}
	row := rowOf(bob.do("GET", mainOrigin+"/", nil, nil).Body.String(), bobID)
	if !strings.Contains(row, `<div class="meta idle">Kept running until `) || !strings.Contains(row, "Let it suspend when idle") {
		t.Errorf("kept row: %s", row)
	}
	det := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil).Body.String()
	if !strings.Contains(det, `<dd id="idle">Kept running by bob until `) || !strings.Contains(det, "; then suspends after 4 h idle") {
		t.Errorf("details: %s", det[strings.Index(det, `id="idle"`)-20:])
	}
	if w := bob.do("POST", mainOrigin+"/keep", url.Values{"id": {bobID}, "on": {"0"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("off: %d", w.Code)
	}
	if row := rowOf(bob.do("GET", mainOrigin+"/", nil, nil).Body.String(), bobID); !strings.Contains(row, "Suspends after 4 h idle") || !strings.Contains(row, "Keep running for 7 days") {
		t.Errorf("after off: %s", row)
	}
}
