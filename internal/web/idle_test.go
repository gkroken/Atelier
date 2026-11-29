package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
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
