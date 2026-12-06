package launcher

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/proxy"
)

// Labels on a session container: the session ID, the owner's account name, and how
// its IDE was reached when it started (port, and whether the proxy strips the session
// prefix), so an upgrade that changes the definition doesn't misroute sessions already
// running (atelier-ff3a68a-N1).
const (
	SessionLabel     = "atelier.session"
	OwnerLabel       = "atelier.owner"
	PortLabel        = "atelier.port"
	StripPrefixLabel = "atelier.strip-prefix"
	// InstanceLabel is the starting Atelier's instance ID (Options.Instance): Reconcile
	// leaves containers labelled with another's alone.
	InstanceLabel = "atelier.instance"
)

// errNotResumable: the container can't carry the session on (gone, not running, no
// address, unknown IDE). Anything else from adopt is a failure to find out, which
// must not cost the user their session (atelier-ff3a68a-F1).
var errNotResumable = errors.New("not resumable")

// inspectTries bounds Inspect retries at startup, when the daemon is often busy.
var inspectTries = []time.Duration{0, 500 * time.Millisecond, 2 * time.Second}

// Reconcile settles the stored sessions against the containers the backend has, at
// startup and before anything is served (spine #3):
//
//   - a running container whose row is "running" and names that very container ID is
//     adopted: listed and reachable again, as before the restart;
//   - a container whose row is "stopping" has its quit finished;
//   - every other container carrying SessionLabel is removed: no row, an ended row,
//     a row that names another container, a "starting" row (a crash mid-start), or a
//     container that no longer runs;
//   - a live row whose container is gone is ended.
//
// Matching on the stored container ID, not the label, means a container that merely
// carries the label can't pose as a session. Whether a container runs is taken from
// Inspect, not List (atelier-ded8461-N1). A container that can't be removed is logged
// and its row left live, so the next startup tries again. Reconcile fails only when
// the store or the backend can't be read at all.
//
// Only this instance's containers are considered (ours): those labelled with its
// Options.Instance, and those from before instance labels whose session has a live row
// here. Another Atelier's containers on the same Docker host are left alone, so a dev
// copy or a test run beside an installed Atelier doesn't remove its sessions. It still
// assumes it is the only Atelier on this store: a second one would take the first's
// starting sessions for crashed ones. HA is not v1.
func (l *Launcher) Reconcile(ctx context.Context) error {
	rows, err := l.store.Live(ctx)
	if err != nil {
		return fmt.Errorf("reconcile: read sessions: %w", err)
	}
	conts, err := l.be.List(ctx, SessionLabel)
	if err != nil {
		return fmt.Errorf("reconcile: list containers: %w", err)
	}
	byID := make(map[string]Record, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	settled := map[string]bool{}      // rows dealt with
	hadContainer := map[string]bool{} // rows whose container was found (and removed)
	var adopted, finished, removed int

	var others int
	for _, c := range conts {
		sid := c.Labels[SessionLabel]
		r, ok := byID[sid]
		if !l.ours(c.Labels, ok) {
			others++
			continue
		}
		// Its own container: the ID the row stored, and the owner it was labelled with.
		mine := ok && r.ContainerID == c.ID && c.Labels[OwnerLabel] == r.Owner && !settled[sid]
		switch {
		case mine && (r.State == StateRunning || r.State == StateSuspended):
			s, err := l.adopt(ctx, r, c.Labels)
			if err != nil && !errors.Is(err, errNotResumable) {
				// Couldn't tell: leave everything as it is and fail startup, so it's
				// retried, rather than remove a session that may be fine.
				// The message says how to give up on it, should it never answer.
				return fmt.Errorf("reconcile: session %s: Docker can't report on its container %s (%w); Atelier starts once it can, or once it's removed (docker rm -f %s), which ends that session", sid, short(c.ID), err, c.ID)
			}
			if err == nil {
				if s.State == StateSuspended && r.State == StateRunning {
					// Its container stopped (a crash mid-suspend, or the IDE died): kept
					// as suspended, files and saved state intact, rather than removed.
					// When it stopped isn't known: counted from when Atelier found it.
					s.Since = time.Now()
					s.SuspendedBy = "" // nobody asked: it stopped on its own
					l.storeOp(ctx, "record suspend", sid, func(c context.Context) error { return l.store.Suspended(c, sid, "") })
				}
				l.mu.Lock()
				l.sessions[s.ID] = s
				l.mu.Unlock()
				settled[sid] = true
				adopted++
				l.log.Info("session adopted", "session", sid, "owner", r.Owner, "ide", r.IDE, "state", s.State)
				l.record(audit.SessionAdopted, r.Owner, sid, "ide", r.IDE, "container", c.ID, "state", s.State)
				continue
			}
			l.log.Warn("session can't be resumed; removing its container", "session", sid, "err", err)
		case mine && r.State == StateStopping:
			// The quit was cut short: finish it, cleanup included.
			if def, err := l.lookup(r.IDE); err == nil && len(def.Cleanup) > 0 {
				if st, err := l.inspect(ctx, c.ID); err == nil && st.Running {
					cctx, cancel := context.WithTimeout(ctx, l.cleanupTimeout)
					if code, err := l.be.Exec(cctx, c.ID, frozen(def.Cleanup)); err != nil || code != 0 {
						l.log.Warn("session cleanup failed; its per-session folder stays in the home", "session", sid, "exit", code, "err", err)
					}
					cancel()
				}
			}
			if l.remove(ctx, sid, c.ID) {
				l.storeOp(ctx, "record quit", sid, func(c context.Context) error { return l.store.End(c, sid, EndQuit, "") })
				l.record(audit.SessionQuit, r.Owner, sid, "finished_at_startup", "true")
				settled[sid] = true
				finished++
			} else {
				settled[sid] = true // left live: next startup retries
			}
			continue
		}
		// Its own container, as far as the row can say: the stored ID, or for a crash
		// between Create and Started (no ID stored yet) the session's label and owner.
		own := ok && (r.ContainerID == c.ID ||
			(r.State == StateStarting && r.ContainerID == "" && c.Labels[OwnerLabel] == r.Owner))
		if !l.remove(ctx, sid, c.ID) {
			if own {
				// Still there: leave the row live, so the next startup tries again
				// (atelier-ff3a68a-F2).
				settled[sid] = true
			}
			continue
		}
		removed++
		l.record(audit.ContainerRemoved, c.Labels[OwnerLabel], sid, "container", c.ID, "why", "leftover at startup")
		if ok && r.ContainerID == c.ID {
			hadContainer[sid] = true
		}
	}

	var ended int
	for _, r := range rows {
		if settled[r.ID] {
			continue
		}
		reason := EndFailed
		switch {
		case r.State == StateStopping:
			reason = EndQuit // its container is gone: the quit is done
		case (r.State == StateRunning || r.State == StateSuspended) && hadContainer[r.ID]:
			reason = EndOrphan // found, but not resumable
		}
		id := r.ID
		l.storeOp(ctx, "record session ended", id, func(c context.Context) error { return l.store.End(c, id, reason, "") })
		l.record(audit.SessionEnded, r.Owner, id, "reason", reason, "at", "startup")
		ended++
	}
	l.log.Info("sessions reconciled", "adopted", adopted, "quits_finished", finished, "containers_removed", removed, "rows_ended", ended, "other_instances_containers", others)
	return nil
}

// ours says whether a container is this instance's to settle: labelled with its
// instance ID, or, from before instance labels, unlabelled with a live row here
// (hasRow). With no instance ID (tests), unlabelled containers are all ours, as before.
func (l *Launcher) ours(labels map[string]string, hasRow bool) bool {
	inst, labelled := labels[InstanceLabel]
	switch {
	case labelled:
		return inst == l.opts.Instance
	case l.opts.Instance == "":
		return true
	default:
		return hasRow
	}
}

// adopt rebuilds a session from its row and its container: running if the row is
// running and the container runs with an address, otherwise suspended (a running
// container of a suspended row is stopped again). Its error wraps errNotResumable
// when the container can't carry the session on (gone, or an IDE this Atelier doesn't
// know); any other error means Atelier couldn't find out.
func (l *Launcher) adopt(ctx context.Context, r Record, labels map[string]string) (*Session, error) {
	def, err := l.lookup(r.IDE)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errNotResumable, err)
	}
	st, err := l.inspect(ctx, r.ContainerID)
	if errors.Is(err, backend.ErrNotFound) {
		return nil, fmt.Errorf("%w: %v", errNotResumable, err)
	}
	if err != nil {
		return nil, err
	}
	// As it was started; containers from before these labels use the definition.
	port, strip := def.Port, def.StripPrefix
	if p, err := strconv.Atoi(labels[PortLabel]); err == nil && p > 0 && p < 65536 {
		port = p
	}
	if v, err := strconv.ParseBool(labels[StripPrefixLabel]); err == nil {
		strip = v
	}
	s := &Session{
		ID: r.ID, Owner: r.Owner, UID: r.UID, IDE: r.IDE, ContainerID: r.ContainerID,
		Route:   proxy.Route{StripPrefix: strip, Background: def.Background, KeepaliveBytes: def.KeepaliveBytes},
		Started: r.Created,
		Since:   r.Since,
		Profile: r.Profile, CPUs: r.CPUs, Memory: r.Memory,
		Name: r.Name, SuspendedBy: r.SuspendedBy, Folder: r.Folder, KeepUntil: r.KeepUntil,
		Image: r.Image, ImageID: r.ImageID,
		State:   StateSuspended,
		cleanup: def.Cleanup, idleSuspend: def.IdleSuspend, inputCheck: def.InputCheck,
		port: port,
	}
	if r.State == StateRunning && st.Running && st.IP != "" {
		s.Route.Target = &url.URL{Scheme: "http", Host: net.JoinHostPort(st.IP, strconv.Itoa(port))}
		s.State = StateRunning
		return s, nil
	}
	if st.Running {
		sctx, cancel := context.WithTimeout(ctx, stopTimeout+10*time.Second)
		if err := l.be.Stop(sctx, r.ContainerID, stopTimeout); err != nil {
			l.log.Warn("stop a suspended session's running container", "session", r.ID, "err", err)
		}
		cancel()
	}
	return s, nil
}

// inspect is Inspect with a few retries for errors other than not-found.
func (l *Launcher) inspect(ctx context.Context, id string) (backend.State, error) {
	var err error
	for _, wait := range inspectTries {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return backend.State{}, ctx.Err()
		}
		var st backend.State
		st, err = l.be.Inspect(ctx, id)
		if err == nil || errors.Is(err, backend.ErrNotFound) {
			return st, err
		}
	}
	return backend.State{}, err
}

// remove removes a container found at startup, and reports whether it's gone.
func (l *Launcher) remove(ctx context.Context, sid, cid string) bool {
	rctx, cancel := context.WithTimeout(ctx, removeTimeout)
	defer cancel()
	if err := l.be.Remove(rctx, cid); err != nil && !errors.Is(err, backend.ErrNotFound) {
		l.log.Warn("remove leftover session container; the next startup tries again", "session", sid, "container", cid, "err", err)
		return false
	}
	l.log.Info("leftover session container removed", "session", sid, "container", cid)
	return true
}

// short is a container ID as docker ps shows it.
func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
