// Package audit records what happened, for the "who opened what when" questions after
// an incident (docs/design/schema.md, the events table). Recording never blocks or
// fails what the user asked for: events go through a bounded queue to a writer, and
// are dropped, with a warning, when the database can't keep up.
//
// Never put a password, token, cookie or other secret in an Event.
package audit

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Kinds of event.
const (
	SignIn              = "signin"
	SignInRefused       = "signin_refused"
	SignOut             = "signout"
	SessionStart        = "session_start"
	SessionStartFailed  = "session_start_failed"
	SessionQuit         = "session_quit"
	SessionSuspend      = "session_suspend"
	SessionResume       = "session_resume"
	SessionAdopted      = "session_adopted"       // listed again after a restart
	SessionEnded        = "session_ended"         // ended by Atelier at startup (detail: reason)
	SessionTerminate    = "session_terminate"     // an admin ended it (Actor: the admin)
	SessionIdleSkipped  = "session_idle_skipped"  // idle, but not suspended (detail: why)
	SessionKeepRunning  = "session_keep_running"  // the owner's Keep running (detail: until, or "off")
	SessionOutputViewed = "session_output_viewed" // an admin read its output (Actor: the admin)
	ContainerRemoved    = "container_removed"
	// The image catalogue: Account is empty; Detail names the image and reference.
	ImagePullStart  = "image_pull_start"  // detail: why ("published" or "retry")
	ImageReady      = "image_ready"       // pulled, or found on the host (detail: digest)
	ImagePullFailed = "image_pull_failed" // detail: error
	ImageMissing    = "image_missing"     // was ready, no longer on the host
	ImagePullRetry  = "image_pull_retry"  // an admin asked for it (Actor: the admin)
)

// ImageKinds are the image catalogue's event kinds.
var ImageKinds = []string{ImagePullStart, ImageReady, ImagePullFailed, ImageMissing, ImagePullRetry}

// Event is one thing that happened.
type Event struct {
	At      time.Time // set by Record when zero
	Kind    string
	Account string // who it is about (a refused sign-in names what was typed)
	Actor   string // who did it, when not Account (an admin)
	Session string
	Addr    string // the client's IP, if a request caused it
	Detail  map[string]string
}

// Recorder takes events. Record never blocks for long and never fails.
type Recorder interface {
	Record(Event)
}

// Nop records nothing.
type Nop struct{}

func (Nop) Record(Event) {}

// Sink stores a batch of events.
type Sink interface {
	Write(ctx context.Context, events []Event) error
}

// Bounds on what one event may carry: an audit row is not a place for payloads.
const (
	maxField   = 256
	maxDetails = 16
	batchSize  = 100
	writeLimit = 5 * time.Second
)

// Async queues events for a Sink, written by Run.
type Async struct {
	sink    Sink
	log     *slog.Logger
	q       chan Event
	dropped atomic.Int64
	now     func() time.Time
}

// NewAsync returns a recorder that queues up to size events for sink.
func NewAsync(sink Sink, size int, log *slog.Logger) *Async {
	return &Async{sink: sink, log: log, q: make(chan Event, size), now: time.Now}
}

// Record queues e, or drops it if the queue is full.
func (a *Async) Record(e Event) {
	if e.At.IsZero() {
		e.At = a.now()
	}
	e = bounded(e)
	select {
	case a.q <- e:
	default:
		if a.dropped.Add(1) == 1 {
			a.log.Warn("audit: queue full, dropping events until the database catches up", "kind", e.Kind)
		}
	}
}

// Run writes queued events in batches until ctx ends, then writes what is still
// queued (bounded) and returns.
func (a *Async) Run(ctx context.Context) {
	for {
		select {
		case e := <-a.q:
			a.write(context.Background(), a.batch(e))
		case <-ctx.Done():
			dctx, cancel := context.WithTimeout(context.Background(), writeLimit)
			defer cancel()
			for {
				select {
				case e := <-a.q:
					a.write(dctx, a.batch(e))
				default:
					return
				}
			}
		}
	}
}

// batch takes first and whatever else is queued, up to batchSize.
func (a *Async) batch(first Event) []Event {
	b := []Event{first}
	for len(b) < batchSize {
		select {
		case e := <-a.q:
			b = append(b, e)
		default:
			return b
		}
	}
	return b
}

func (a *Async) write(parent context.Context, b []Event) {
	ctx, cancel := context.WithTimeout(parent, writeLimit)
	defer cancel()
	if err := a.sink.Write(ctx, b); err != nil {
		a.log.Warn("audit: events not stored", "count", len(b), "err", err)
		return
	}
	if n := a.dropped.Swap(0); n > 0 {
		a.log.Warn("audit: events were dropped while the queue was full", "count", n)
	}
}

// bounded clips every field and caps the details.
func bounded(e Event) Event {
	e.Kind, e.Account, e.Actor, e.Session, e.Addr = clip(e.Kind), clip(e.Account), clip(e.Actor), clip(e.Session), clip(e.Addr)
	if len(e.Detail) > 0 {
		d := make(map[string]string, min(len(e.Detail), maxDetails))
		for k, v := range e.Detail {
			if len(d) == maxDetails {
				break
			}
			d[clip(k)] = clip(v)
		}
		e.Detail = d
	}
	return e
}

// clip makes s storable and short: invalid UTF-8 and NUL (which PostgreSQL text and
// jsonb refuse, failing the whole batch with it: atelier-0e58af7-F2) become U+FFFD,
// then it is cut to maxField bytes on a character boundary.
func clip(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
	if len(s) <= maxField {
		return s
	}
	s = s[:maxField]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
