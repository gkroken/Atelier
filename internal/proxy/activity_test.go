package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/session"
)

// A request counts as user activity unless it is one of the IDE's own polls; a request
// for a session that doesn't resolve counts for nothing.
func TestActivityFromRequests(t *testing.T) {
	ide := fakeIDE(t)
	id, other := session.NewID(), session.NewID()
	act := NewActivity()
	p := New(mapResolver{id: {Target: mustURL(t, ide.URL), StripPrefix: true, Background: []string{"/events/", "/api/status"}}},
		Options{Logger: quiet(), Activity: act})
	front := httptest.NewServer(p)
	defer front.Close()
	for _, path := range []string{"/s/" + id + "/events/get_events", "/s/" + id + "/api/status?x=1", "/s/" + other + "/anything"} {
		resp, err := http.Get(front.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if !act.LastActive(id).IsZero() || !act.LastActive(other).IsZero() {
		t.Fatalf("background polls or an unresolved session counted: %v %v", act.LastActive(id), act.LastActive(other))
	}
	before := time.Now()
	resp, err := http.Get(front.URL + "/s/" + id + "/rpc/console_input")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := act.LastActive(id); got.Before(before) {
		t.Errorf("a user request didn't count: %v", got)
	}
	act.Forget(id)
	if !act.LastActive(id).IsZero() {
		t.Error("Forget kept the session")
	}
}

// A Background entry with a method matches through the proxy by the request's own
// method: JupyterLab's file browser polls with GET, and a save under the same path,
// a PUT, is the user (atelier-f32d6c7-F2).
func TestActivityBackgroundByMethod(t *testing.T) {
	ide := fakeIDE(t)
	id := session.NewID()
	act := NewActivity()
	p := New(mapResolver{id: {Target: mustURL(t, ide.URL), Background: []string{"GET /api/contents"}}},
		Options{Logger: quiet(), Activity: act})
	front := httptest.NewServer(p)
	defer front.Close()
	do := func(method string) {
		t.Helper()
		rq, _ := http.NewRequest(method, front.URL+"/s/"+id+"/api/contents/work/a.ipynb", strings.NewReader("{}"))
		resp, err := http.DefaultClient.Do(rq)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	do("GET")
	if got := act.LastActive(id); !got.IsZero() {
		t.Fatalf("the GET poll counted: %v", got)
	}
	before := time.Now()
	do("PUT")
	if got := act.LastActive(id); got.Before(before) {
		t.Errorf("the PUT (a save) didn't count: %v", got)
	}
}

func TestBackgroundMatch(t *testing.T) {
	entries := []string{"/events/", "GET /api/contents", "GET /api/kernels"}
	for _, c := range []struct {
		method, rest string
		want         bool
	}{
		{"POST", "/events/get_events", true}, // no method: every method
		{"GET", "/events", false},
		{"GET", "/api/contents/work?content=1", true},
		{"PUT", "/api/contents/work/a.ipynb", false}, // a save is the user
		{"POST", "/api/contents/work", false},
		{"GET", "/api/kernels/k1/channels", true}, // the upgrade: its bytes decide
		{"POST", "/api/kernels", false},
		{"GET", "/lab", false},
	} {
		if got := background(c.method, c.rest, entries); got != c.want {
			t.Errorf("%s %s: background %v, want %v", c.method, c.rest, got, c.want)
		}
	}
}

// On a websocket, data from the browser counts once a minute's total passes the
// keepalive level; heartbeats below it don't, control frames (pongs) never do, and
// data from the IDE never does.
func TestActivityFromWebsocket(t *testing.T) {
	ide := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		brw.WriteString(strings.Repeat("o", 4096)) // the IDE talking: never activity
		brw.Flush()
		io.Copy(io.Discard, brw)
	}))
	defer ide.Close()
	id := session.NewID()
	act := NewActivity()
	clock := time.Date(2026, 11, 29, 10, 0, 5, 0, time.UTC)
	act.now = func() time.Time { return clock }
	// The upgrade request itself is under Background, so only the bytes decide.
	p := New(mapResolver{id: {Target: mustURL(t, ide.URL), StripPrefix: true, Background: []string{"/ws"}, KeepaliveBytes: 100}},
		Options{Logger: quiet(), Activity: act})
	front := httptest.NewServer(p)
	defer front.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(front.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "GET /s/%s/ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n", id)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	if _, err := io.ReadFull(br, make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	// send writes one binary frame of n bytes in all (6 of header and mask key),
	// after a pong, which counts for nothing.
	send := func(n int) {
		t.Helper()
		if _, err := conn.Write(append(wsFrame(0xA, true, 0), wsFrame(0x2, true, n-6)...)); err != nil {
			t.Fatal(err)
		}
	}
	waitBytes := func(want int) {
		t.Helper()
		for i := 0; i < 200; i++ {
			act.mu.Lock()
			got := act.ws[id].bytes
			act.mu.Unlock()
			if got == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("the proxy didn't count %d bytes", want)
	}
	send(60)
	waitBytes(60)
	if !act.LastActive(id).IsZero() {
		t.Fatal("heartbeats counted as activity")
	}
	act.mu.Lock()                  // the proxy reads the clock under this lock
	clock = clock.Add(time.Minute) // a new minute: the count starts again
	want := clock
	act.mu.Unlock()
	send(60)
	waitBytes(60)
	if !act.LastActive(id).IsZero() {
		t.Fatal("two minutes of heartbeats added up to activity")
	}
	send(50) // 110 in this minute
	waitBytes(110)
	if got := act.LastActive(id); !got.Equal(want) {
		t.Errorf("typing didn't count: %v", got)
	}
	act.mu.Lock()
	clock = clock.Add(time.Minute)
	act.mu.Unlock()
	for i := 0; i < 40; i++ { // 240 bytes of pongs in a minute: still nothing
		if _, err := conn.Write(wsFrame(0xA, true, 0)); err != nil {
			t.Fatal(err)
		}
	}
	send(7) // a 1-byte frame after them: the pongs are skipped, not just this minute's
	waitBytes(7)
	if got := act.LastActive(id); !got.Equal(want) {
		t.Errorf("pongs counted: last active %v, want %v", got, want)
	}
}
