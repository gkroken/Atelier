// Package launcher starts, tracks and stops sessions. It turns an account and an IDE
// definition into a container through the backend (ADR-0003), and it is the proxy's
// Resolver: the one place that decides whether a request may reach a session.
package launcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/proxy"
	"github.com/gkroken/Atelier/internal/session"
)

// Account is a user as the OS knows them. Spine #2 fills it from getpwnam and
// getgrouplist after sign-in; until then the spike binary fills it from os/user.
type Account struct {
	Name  string
	UID   int
	GID   int
	Group string // name of the primary group; the user name if empty
	Home  string // the home folder on the host; mounted at the same path inside
}

// Session is one running session.
type Session struct {
	ID          string
	Owner       string // Account.Name
	UID         int    // the account ID it runs as, fixed at start
	IDE         string
	ContainerID string
	Route       proxy.Route
	Started     time.Time
	// State is StateRunning or StateSuspended. Only a running session is routed.
	State string
	// Since is when it entered State (for a session adopted at startup, as stored).
	Since time.Time
	// Profile is the name of the profile it was started with, and CPUs and Memory
	// (bytes) the limits it got; empty and zero without limits.
	Profile string
	CPUs    int
	Memory  int64
	// Name is what the user called it (CleanName); empty: none, show the IDE's title.
	Name string
	// Folder is where it opens, relative to the owner's home; empty: the home.
	Folder string
	// SuspendedBy says, while suspended, who suspended it (SuspendedBy*); empty if
	// not known, as for a session found stopped at startup.
	SuspendedBy string
	// KeepUntil is the owner's Keep running choice: until then the idle timer doesn't
	// suspend it. Zero, or past: off.
	KeepUntil time.Time
	// Image is the reference of the image it was started from, as configured then,
	// and ImageID the image that actually ran ("sha256:…").
	Image   string
	ImageID string

	cleanup     []string // the definition's Cleanup
	idleSuspend bool     // the definition's IdleSuspend
	inputCheck  []string // the definition's InputCheck
	port        int      // the IDE's port in the container, as started
	// Doing is "suspending" or "resuming" while that is under way, else "". Only one
	// suspend, resume or quit runs at a time; Resolve doesn't route while one does.
	Doing string
}

// What a session can be Doing.
const (
	DoingSuspend = "suspending"
	DoingResume  = "resuming"
)

// Identify returns who is making a request, or false if nobody is signed in.
type Identify func(r *http.Request) (user string, ok bool)

// Options configure a Launcher.
type Options struct {
	// HealthTimeout bounds how long Start waits for the IDE's health check.
	HealthTimeout time.Duration
	Logger        *slog.Logger
	// Store keeps sessions across restarts (spine #3). Required.
	Store Store
	// Audit records session starts, failed starts, quits, and what Reconcile did.
	// Default: nothing.
	Audit audit.Recorder
	// Lookup finds an IDE definition by name, for a session's suspend, resume and
	// cleanup steps. Default: ide.Lookup (tests elsewhere pass their own).
	Lookup func(name string) (ide.Definition, error)
	// Policy decides each user's profiles and session cap (ADR-0013). Nil: no limits
	// and no cap (tests; cmd/atelier always sets one).
	Policy Policy
	// Images is the image catalogue sessions start from (ADR-0014). Nil: each IDE's
	// own image (tests; cmd/atelier always sets one).
	Images *Catalogue
	// History reads a session's recorded events for the admin timeline; nil: none.
	History History
	// Activity and IdleTimeout drive the idle timer (RunIdle); without either it is
	// off. Activity is the proxy's record of user activity.
	Activity    ActivitySource
	IdleTimeout time.Duration
	// KeepRunningMax is how long Keep running lasts once turned on (limits.keepRunningMax);
	// 0: not offered.
	KeepRunningMax time.Duration
	// ShowOutput lets administrators read a session's last lines of output
	// (admin.showSessionOutput); off by default.
	ShowOutput bool
	// Instance labels the containers this Atelier starts (InstanceLabel), so Reconcile
	// tells them from another Atelier's on the same Docker host: the database's
	// instance ID. Empty (tests): no label, and every unlabelled container is ours.
	Instance string
}

// Launcher manages sessions on one backend.
type Launcher struct {
	be       backend.Backend
	store    Store
	identify Identify
	opts     Options
	health   *http.Client
	log      *slog.Logger
	// cleanupTimeout is defaultCleanupTimeout; tests shorten it.
	cleanupTimeout time.Duration
	// idleSt is the idle timer's state per running session, under idleMu: RunIdle
	// writes it, IdleAt reads it for the pages.
	idleMu sync.Mutex
	idleSt map[string]*idleState
	// usage is what RunUsage last read per running session, under usageMu.
	usageMu sync.Mutex
	usage   map[string]*usageState
	// lookup is Options.Lookup; tests in this package replace it.
	lookup func(name string) (ide.Definition, error)

	mu       sync.Mutex
	sessions map[string]*Session
	// quitting counts quits in progress: their sessions are off the list but their
	// containers may still be there. QuitAll waits for it to reach zero (on idle).
	quitting int
	idle     *sync.Cond
	// starting counts each user's starts that have passed the cap check but aren't
	// listed yet, so two starts at once can't both get under the cap.
	starting map[string]int
}

// New returns a Launcher.
func New(be backend.Backend, identify Identify, opts Options) *Launcher {
	if opts.HealthTimeout == 0 {
		opts.HealthTimeout = 60 * time.Second
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	if opts.Store == nil {
		panic("launcher: Options.Store is required")
	}
	if opts.Audit == nil {
		opts.Audit = audit.Nop{}
	}
	if opts.Lookup == nil {
		opts.Lookup = ide.Lookup
	}
	l := &Launcher{
		be: be, store: opts.Store, identify: identify, lookup: opts.Lookup, opts: opts, log: log, cleanupTimeout: defaultCleanupTimeout,
		health: &http.Client{
			Timeout:       2 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		sessions: map[string]*Session{},
		starting: map[string]int{},
	}
	l.idle = sync.NewCond(&l.mu)
	return l
}

var _ proxy.Resolver = (*Launcher)(nil)

// StartOptions are the user's choices for a new session.
type StartOptions struct {
	Profile string // empty: the smallest granted
	Name    string // empty: none; else CleanName must accept it
	Folder  string // in the home, as typed ("~/x" or "x"); empty: the home
	Image   string // a catalogue image's name; empty: the first ready one for the IDE
}

// Start is StartWith with only a profile.
func (l *Launcher) Start(ctx context.Context, acct Account, def ide.Definition, profile string) (*Session, error) {
	return l.StartWith(ctx, acct, def, StartOptions{Profile: profile})
}

// StartWith creates and starts a session for acct running def, with the chosen
// profile and name, waits until the IDE passes its health check, and registers it.
// The profile must be granted to acct, and acct must be under their session cap
// (ErrProfile, ErrAtCap): both decided here, by the Policy. A name CleanName refuses
// is ErrName. The image must be a ready catalogue image that provides def (ErrImage).
// On any failure the container is removed.
func (l *Launcher) StartWith(ctx context.Context, acct Account, def ide.Definition, o StartOptions) (*Session, error) {
	name, err := CleanName(o.Name)
	if err != nil {
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
	}
	folder, err := ide.CleanFolder(o.Folder)
	if err != nil {
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
	}
	image := def.Image
	if l.opts.Images != nil {
		im, err := l.opts.Images.Choose(def.Name, o.Image)
		if err != nil {
			return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
		}
		image = im.Reference
	}
	profile := o.Profile
	g, err := l.Grant(ctx, acct.Name)
	if err != nil {
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
	}
	prof, err := pick(g, profile)
	if err != nil {
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
	}
	// A place under the cap is held from here until the session is listed or the
	// start fails.
	l.mu.Lock()
	if g.Cap > 0 && l.activeLocked(acct.Name) >= g.Cap {
		l.mu.Unlock()
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, AtCapError{g.Cap})
	}
	l.starting[acct.Name]++
	l.mu.Unlock()
	listed := false
	defer func() {
		if !listed {
			l.mu.Lock()
			l.unreserveLocked(acct.Name)
			l.mu.Unlock()
		}
	}()
	id := session.NewID()
	params := ide.Params{SessionID: id, User: acct.Name, Home: acct.Home, Prefix: proxy.Prefix + id, Folder: folder}
	env, err := def.SessionEnv(params)
	if err != nil {
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
	}
	group := acct.Group
	if group == "" {
		group = acct.Name
	}
	if !ide.ValidName(group) {
		// It goes into the container's /etc/group, so the same rule as user names.
		return nil, fmt.Errorf("start %s session for %s: group name %q not allowed", def.Name, acct.Name, group)
	}
	spec := backend.Spec{
		Name:       "atelier-" + id,
		Image:      image,
		Entrypoint: def.Entrypoint,
		Cmd:        def.Cmd,
		Env:        env,
		UID:        acct.UID,
		GID:        acct.GID,
		// Same path inside as outside, as on Workbench: absolute paths in users' scripts
		// keep working.
		Home: backend.Mount{Source: acct.Home, Target: acct.Home},
		// Every field of these lines is checked: names by ValidName, the home by
		// SessionEnv's Params.Validate (ide.PasswdSafe); IDs are numbers.
		Files: []backend.File{
			{Path: "/etc/passwd", Mode: 0o644, Content: fmt.Appendf(nil, "%s:x:%d:%d::%s:/bin/bash\n", acct.Name, acct.UID, acct.GID, acct.Home)},
			{Path: "/etc/group", Mode: 0o644, Content: fmt.Appendf(nil, "%s:x:%d:%s\n", group, acct.GID, acct.Name)},
		},
		CPUs:   prof.CPUs,
		Memory: prof.Memory,
		Labels: map[string]string{
			SessionLabel:     id,
			OwnerLabel:       acct.Name,
			"atelier.ide":    def.Name,
			PortLabel:        strconv.Itoa(def.Port),
			StripPrefixLabel: strconv.FormatBool(def.StripPrefix),
		},
	}
	if l.opts.Instance != "" {
		spec.Labels[InstanceLabel] = l.opts.Instance
	}
	for _, f := range def.Files {
		spec.Files = append(spec.Files, backend.File{Path: f.Path, Mode: f.Mode, Content: f.Content})
	}
	// The row first: a crash after Create then leaves a row naming the session, and
	// Reconcile removes its container; never a container nothing knows about.
	now := time.Now()
	sctx, cancel := context.WithTimeout(ctx, storeTimeout)
	err = l.store.Begin(sctx, Record{
		ID: id, Owner: acct.Name, UID: acct.UID, IDE: def.Name, Image: image, Created: now,
		Profile: prof.Name, CPUs: prof.CPUs, Memory: prof.Memory, Name: name, Folder: folder,
	})
	cancel()
	if err != nil {
		return nil, fmt.Errorf("start %s session for %s: record it: %w", def.Name, acct.Name, err)
	}
	ended := func() {
		ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
		defer cancel()
		if err := l.store.End(ectx, id, EndFailed, ""); err != nil {
			l.log.Warn("record failed session start; the next startup ends it", "session", id, "err", err)
		}
	}
	cid, err := l.be.Create(ctx, spec)
	if err != nil {
		if errors.Is(err, backend.ErrImageNotPresent) && l.opts.Images != nil {
			l.opts.Images.Missing(image)
			err = fmt.Errorf("%w: %w", ErrImage, err)
		}
		ended()
		l.record(audit.SessionStartFailed, acct.Name, id, "ide", def.Name, "error", err.Error())
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
	}
	fail := func(err error) (*Session, error) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeTimeout)
		defer cancel()
		if rerr := l.be.Remove(rctx, cid); rerr != nil {
			// The row stays "starting": the next startup removes the container.
			l.log.Warn("remove failed session container", "session", id, "err", rerr)
		} else {
			ended()
		}
		l.record(audit.SessionStartFailed, acct.Name, id, "ide", def.Name, "container", cid, "error", err.Error())
		return nil, fmt.Errorf("start %s session for %s: %w", def.Name, acct.Name, err)
	}
	if err := l.be.Start(ctx, cid); err != nil {
		return fail(err)
	}
	target, err := l.waitHealthy(ctx, cid, def, params.Prefix)
	if err != nil {
		return fail(err)
	}
	st, err := l.be.Inspect(ctx, cid)
	if err != nil {
		return fail(err)
	}
	sctx, cancel = context.WithTimeout(ctx, storeTimeout)
	err = l.store.Started(sctx, id, cid, st.Image)
	cancel()
	if err != nil {
		return fail(fmt.Errorf("record it: %w", err))
	}
	s := &Session{
		ID: id, Owner: acct.Name, UID: acct.UID, IDE: def.Name, ContainerID: cid,
		Route:   proxy.Route{Target: target, StripPrefix: def.StripPrefix, Background: def.Background, KeepaliveBytes: def.KeepaliveBytes},
		Started: now,
		Since:   now,
		Profile: prof.Name, CPUs: prof.CPUs, Memory: prof.Memory,
		Name:   name,
		Folder: folder,
		Image:  image, ImageID: st.Image,
		State:   StateRunning,
		cleanup: def.Cleanup, idleSuspend: def.IdleSuspend, inputCheck: def.InputCheck,
		port: def.Port,
	}
	// The caller gets a copy, as from Resume and List: State, Since, Doing and Route
	// change later under l.mu.
	out := *s
	l.mu.Lock()
	l.sessions[id] = s
	l.unreserveLocked(acct.Name)
	listed = true
	l.mu.Unlock()
	l.log.Info("session started", "session", id, "owner", acct.Name, "ide", def.Name)
	l.record(audit.SessionStart, acct.Name, id, "ide", def.Name, "image", image, "image_id", st.Image, "container", cid)
	return &out, nil
}

// waitHealthy polls the container until it has an address and the IDE's health check
// passes, or the timeout runs out. A container that exits stops the wait at once.
func (l *Launcher) waitHealthy(parent context.Context, cid string, def ide.Definition, prefix string) (*url.URL, error) {
	// The health path is relative to the session root; an IDE that keeps the prefix
	// expects it on every request, health checks included.
	healthPath := def.Health.Path
	if !def.StripPrefix {
		healthPath = prefix + healthPath
	}
	ctx, cancel := context.WithTimeout(parent, l.opts.HealthTimeout)
	defer cancel()
	var target *url.URL
	for {
		st, err := l.be.Inspect(ctx, cid)
		if err != nil {
			return nil, err
		}
		if !st.Running {
			if st.ExitCode == ide.ExitNoFolder {
				return nil, ErrNoFolder
			}
			return nil, fmt.Errorf("container exited with code %d before the IDE was up", st.ExitCode)
		}
		if st.IP != "" {
			if target == nil {
				target = &url.URL{Scheme: "http", Host: net.JoinHostPort(st.IP, strconv.Itoa(def.Port))}
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target.String()+healthPath, nil)
			if resp, err := l.health.Do(req); err == nil {
				resp.Body.Close()
				if resp.StatusCode <= def.Health.MaxStatus {
					return target, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			if err := parent.Err(); err != nil {
				// The caller gave up (the browser went away); not a slow IDE.
				return nil, fmt.Errorf("waiting for the IDE: %w", err)
			}
			return nil, fmt.Errorf("IDE not healthy after %v", l.opts.HealthTimeout)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Resolve implements proxy.Resolver, and is where access to a session is decided:
// only the session's owner reaches it. Anyone else, including nobody signed in, gets
// ErrNoSession, the same answer as for a session that doesn't exist.
func (l *Launcher) Resolve(r *http.Request, id string) (proxy.Route, error) {
	user, ok := l.identify(r)
	if !ok {
		return proxy.Route{}, proxy.ErrNoSession
	}
	// State, Doing and Route change under l.mu (suspend, resume): read them under it
	// too (atelier-0740cf8-F2).
	l.mu.Lock()
	defer l.mu.Unlock()
	s, found := l.sessions[id]
	if !found || s.Owner != user || s.State != StateRunning || s.Doing != "" {
		return proxy.Route{}, proxy.ErrNoSession
	}
	return s.Route, nil
}

// frozen wraps a definition's cleanup so that it runs with the session's other
// processes stopped (SIGSTOP), and they stay stopped until the container goes. An IDE
// in use keeps writing to its per-session folder (a connected RStudio, to monitored/)
// and would recreate it between the cleanup's rm and the container's removal, leaving
// it in the home (atelier-bd91334-N1). A second pass catches a child forked during the
// first. Spared: PID 1, the container's init, and the wrapper itself (exec keeps its
// PID for the cleanup). Processes of another account can't be signalled and are left.
// Generic: it knows no IDE, so ADR-0008 holds.
func frozen(cleanup []string) []string {
	return append([]string{"/bin/sh", "-c", freezeScript, "atelier-cleanup"}, cleanup...)
}

const freezeScript = `for pass in 1 2; do
  for d in /proc/[0-9]*; do
    p=${d#/proc/}
    [ "$p" = 1 ] || [ "$p" = "$$" ] || kill -STOP "$p" 2>/dev/null || :
  done
done
exec "$@"`

// thaw resumes every process in a container frozen for a cleanup, when the quit fails
// and the session is listed again.
var thaw = []string{"/bin/sh", "-c", `for d in /proc/[0-9]*; do kill -CONT "${d#/proc/}" 2>/dev/null || :; done`}

// Bounds on the steps of a quit: a definition's cleanup (best effort), then removing
// the container (essential).
const (
	defaultCleanupTimeout = 15 * time.Second
	removeTimeout         = 30 * time.Second
	// storeTimeout bounds each write to the Store.
	storeTimeout = 10 * time.Second
)

// ErrNotFound: no such session for that user.
var ErrNotFound = errors.New("session not found")

// ErrNoFolder: the IDE exited at start or resume because the session's folder isn't
// one its owner can open (ide.FolderCheck).
var ErrNoFolder = errors.New("the session's folder doesn't exist or can't be opened")

// Quit stops and removes a session's container. Files in the home folder stay. Only the
// owner may quit their session (admins come with spine #7).
func (l *Launcher) Quit(ctx context.Context, user, id string) error {
	return l.quit(ctx, user, id, EndQuit, "", "")
}

// quit is Quit of user's session, recorded with reason (End*) and, for an admin's
// Terminate, who did it (actor).
func (l *Launcher) quit(ctx context.Context, user, id, reason, actor, message string) error {
	l.mu.Lock()
	s, ok := l.sessions[id]
	if !ok || s.Owner != user {
		l.mu.Unlock()
		return ErrNotFound
	}
	if s.Doing != "" {
		l.mu.Unlock()
		return ErrBusy
	}
	delete(l.sessions, id)
	l.quitting++
	was := s.State
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.quitting--
		if l.quitting == 0 {
			l.idle.Broadcast()
		}
		l.mu.Unlock()
	}()
	// Once begun, a quit finishes on its own time, not the caller's: a browser that
	// disconnects or a request deadline must not leave the container running with no
	// session pointing at it (atelier-e0eb765-F1). Each step has its own bound.
	ctx = context.WithoutCancel(ctx)
	// Not fatal: if it can't be recorded, the row stays "running" and the next
	// startup, finding no container, ends it.
	l.storeOp(ctx, "record quit begun", id, func(c context.Context) error { return l.store.Stopping(c, id) })
	if len(s.cleanup) > 0 && was == StateSuspended {
		// The cleanup runs in the container: start it for that (the IDE needn't come
		// up), or the per-session folder would stay in the home.
		sctx, cancel := context.WithTimeout(ctx, removeTimeout)
		if err := l.be.Start(sctx, s.ContainerID); err != nil {
			l.log.Warn("start suspended session for its cleanup", "session", id, "err", err)
		}
		cancel()
	}
	if len(s.cleanup) > 0 {
		// In the container, as the user: Atelier's account can't delete their files.
		cctx, cancel := context.WithTimeout(ctx, l.cleanupTimeout)
		code, err := l.be.Exec(cctx, s.ContainerID, frozen(s.cleanup))
		cancel()
		if err != nil || code != 0 {
			l.log.Warn("session cleanup failed; its per-session folder stays in the home", "session", id, "owner", user, "exit", code, "err", err)
		}
	}
	rctx, cancel := context.WithTimeout(ctx, removeTimeout)
	defer cancel()
	if err := l.be.Remove(rctx, s.ContainerID); err != nil && !errors.Is(err, backend.ErrNotFound) {
		// Still there: list it again, so its owner can quit it again.
		if len(s.cleanup) > 0 {
			// The cleanup froze the IDE: let it run again, for its owner or for the stop.
			tctx, cancel := context.WithTimeout(ctx, removeTimeout)
			if code, terr := l.be.Exec(tctx, s.ContainerID, thaw); terr != nil || code != 0 {
				l.log.Warn("resume the session's processes after a failed quit", "session", id, "exit", code, "err", terr)
			}
			cancel()
		}
		if was == StateSuspended {
			// It was started for the cleanup: stop it again, it stays suspended.
			sctx, cancel := context.WithTimeout(ctx, stopTimeout+10*time.Second)
			if serr := l.be.Stop(sctx, s.ContainerID, stopTimeout); serr != nil {
				l.log.Warn("stop suspended session after failed quit", "session", id, "err", serr)
			}
			cancel()
		}
		l.storeOp(ctx, "record quit undone", id, func(c context.Context) error { return l.store.Unstop(c, id, was) })
		l.mu.Lock()
		l.sessions[id] = s
		l.mu.Unlock()
		return fmt.Errorf("quit session %s: %w", id, err)
	}
	l.storeOp(ctx, "record quit", id, func(c context.Context) error { return l.store.End(c, id, reason, message) })
	if l.opts.Activity != nil {
		l.opts.Activity.Forget(id)
	}
	if actor != "" {
		// The message goes to the owner and the events table, never to the log.
		l.log.Info("session terminated", "session", id, "owner", user, "actor", actor, "message", message != "")
		if message != "" {
			l.recordAs(audit.SessionTerminate, user, actor, id, "message", message)
		} else {
			l.recordAs(audit.SessionTerminate, user, actor, id)
		}
		return nil
	}
	l.log.Info("session quit", "session", id, "owner", user)
	l.record(audit.SessionQuit, user, id)
	return nil
}

// record writes an audit event about a session: details are key, value pairs.
func (l *Launcher) record(kind, owner, id string, kv ...string) {
	l.recordAs(kind, owner, "", id, kv...)
}

// recordAs records an event about owner's session done by actor ("" when the owner
// or Atelier did it).
func (l *Launcher) recordAs(kind, owner, actor, id string, kv ...string) {
	var d map[string]string
	if len(kv) > 0 {
		d = make(map[string]string, len(kv)/2)
		for i := 0; i+1 < len(kv); i += 2 {
			d[kv[i]] = kv[i+1]
		}
	}
	l.opts.Audit.Record(audit.Event{Kind: kind, Account: owner, Actor: actor, Session: id, Detail: d})
}

// storeOp runs one Store write with its own bound, logging a failure: for writes a
// later startup's Reconcile can settle, so they needn't fail what the user asked for.
func (l *Launcher) storeOp(ctx context.Context, what, id string, op func(context.Context) error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	if err := op(ctx); err != nil {
		l.log.Warn(what+" failed; the next startup settles it", "session", id, "err", err)
	}
}

// List returns user's sessions, oldest first. Never anyone else's.
// Get returns user's session id, if they have one by that id: a copy, as List gives.
func (l *Launcher) Get(user, id string) (Session, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sessions[id]
	if !ok || s.Owner != user {
		return Session{}, false
	}
	return *s, true
}

func (l *Launcher) List(user string) []Session {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Session
	for _, s := range l.sessions {
		if s.Owner == user {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

// Drain waits until no quit is in progress, or ctx ends. Shutdown calls it: sessions
// themselves keep running through a restart (Reconcile adopts them), but a quit the
// user asked for should finish. One cut short leaves its row "stopping", and the next
// startup's Reconcile finishes it.
func (l *Launcher) Drain(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		l.mu.Lock()
		for l.quitting > 0 {
			l.idle.Wait()
		}
		l.mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
