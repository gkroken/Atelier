package proxy

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Activity records when each session last saw user activity through the proxy
// (docs/design/idle.md): a request the IDE doesn't make on its own, or more websocket
// data from the browser in a minute than its heartbeats. Data from the IDE to the
// browser never counts: a running job shows up as CPU instead. In memory only: a
// restart restarts every clock, which errs towards busy.
type Activity struct {
	mu   sync.Mutex
	last map[string]time.Time
	ws   map[string]wsMinute
	now  func() time.Time
}

// wsMinute is the websocket data from the browser in one wall-clock minute.
type wsMinute struct {
	minute time.Time
	bytes  int
}

// NewActivity returns an empty Activity.
func NewActivity() *Activity {
	return &Activity{last: map[string]time.Time{}, ws: map[string]wsMinute{}, now: time.Now}
}

// LastActive is when session id last saw user activity; zero if never since Atelier
// started.
func (a *Activity) LastActive(id string) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last[id]
}

// Forget drops what is known about session id, once it has ended.
func (a *Activity) Forget(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.last, id)
	delete(a.ws, id)
}

func (a *Activity) touch(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.last[id] = a.now()
}

// wsRead counts n bytes of data read from the browser on one of session id's
// websockets (control frames are not counted: countingConn).
// Once this minute's total passes keepalive, the session was active now.
func (a *Activity) wsRead(id string, n, keepalive int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	m := a.ws[id]
	if minute := now.Truncate(time.Minute); !m.minute.Equal(minute) {
		m = wsMinute{minute: minute}
	}
	m.bytes += n
	a.ws[id] = m
	if m.bytes > keepalive {
		a.last[id] = now
	}
}

// background says whether a request (its method, and rest: the escaped path after
// /s/<id>) is one of the IDE's own polling requests. An entry is a path prefix, for
// every method, or "METHOD /prefix" for that method only: JupyterLab polls with GET
// under the same paths it saves to with PUT.
func background(method, rest string, entries []string) bool {
	for _, e := range entries {
		if m, path, ok := strings.Cut(e, " "); ok {
			if m == method && strings.HasPrefix(rest, path) {
				return true
			}
		} else if strings.HasPrefix(rest, e) {
			return true
		}
	}
	return false
}

// countingWriter hands ReverseProxy a hijacked connection that counts what the
// browser sends on an upgraded (websocket) connection.
type countingWriter struct {
	http.ResponseWriter
	read      func(n int)
	websocket bool // the request asked for a websocket: count its data frames only
}

func (c *countingWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *countingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(c.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	cc := &countingConn{Conn: conn, read: c.read}
	if c.websocket {
		cc.frames = &wsFrames{}
	}
	return cc, brw, nil
}

// countingConn counts what the browser sends: on a websocket, the bytes of data frames
// only (wsFrames); on any other upgraded protocol, every byte.
type countingConn struct {
	net.Conn
	read   func(n int)
	frames *wsFrames
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		k := n
		if c.frames != nil {
			k = c.frames.feed(b[:n])
		}
		if k > 0 {
			c.read(k)
		}
	}
	return n, err
}
