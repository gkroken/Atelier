package launcher

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"

	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/proxy"
)

// Labels on a session container: the session ID and the owner's account name.
const (
	SessionLabel = "atelier.session"
	OwnerLabel   = "atelier.owner"
)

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
// It assumes it is the only Atelier on this store and backend: a second one would
// take the first's starting sessions for crashed ones. HA is not v1.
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

	for _, c := range conts {
		sid := c.Labels[SessionLabel]
		r, ok := byID[sid]
		// Its own container: the ID the row stored, and the owner it was labelled with.
		mine := ok && r.ContainerID == c.ID && c.Labels[OwnerLabel] == r.Owner && !settled[sid]
		switch {
		case mine && r.State == StateRunning:
			s, err := l.adopt(ctx, r)
			if err == nil {
				l.mu.Lock()
				l.sessions[s.ID] = s
				l.mu.Unlock()
				settled[sid] = true
				adopted++
				l.log.Info("session adopted", "session", sid, "owner", r.Owner, "ide", r.IDE)
				continue
			}
			l.log.Warn("session can't be resumed; removing its container", "session", sid, "err", err)
		case mine && r.State == StateStopping:
			// The quit was cut short: finish it, cleanup included.
			if def, err := l.lookup(r.IDE); err == nil && len(def.Cleanup) > 0 {
				if st, err := l.be.Inspect(ctx, c.ID); err == nil && st.Running {
					cctx, cancel := context.WithTimeout(ctx, l.cleanupTimeout)
					if code, err := l.be.Exec(cctx, c.ID, def.Cleanup); err != nil || code != 0 {
						l.log.Warn("session cleanup failed; its per-session folder stays in the home", "session", sid, "exit", code, "err", err)
					}
					cancel()
				}
			}
			if l.remove(ctx, sid, c.ID) {
				l.storeOp(ctx, "record quit", sid, func(c context.Context) error { return l.store.End(c, sid, EndQuit) })
				settled[sid] = true
				finished++
			} else {
				settled[sid] = true // left live: next startup retries
			}
			continue
		}
		if !l.remove(ctx, sid, c.ID) {
			if ok && r.ContainerID == c.ID {
				settled[sid] = true // its own container is still there: leave the row live
			}
			continue
		}
		removed++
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
		case r.State == StateRunning && hadContainer[r.ID]:
			reason = EndOrphan // found, but not resumable
		}
		id := r.ID
		l.storeOp(ctx, "record session ended", id, func(c context.Context) error { return l.store.End(c, id, reason) })
		ended++
	}
	l.log.Info("sessions reconciled", "adopted", adopted, "quits_finished", finished, "containers_removed", removed, "rows_ended", ended)
	return nil
}

// adopt rebuilds a running session from its row and its container.
func (l *Launcher) adopt(ctx context.Context, r Record) (*Session, error) {
	def, err := l.lookup(r.IDE)
	if err != nil {
		return nil, err
	}
	st, err := l.be.Inspect(ctx, r.ContainerID)
	if err != nil {
		return nil, err
	}
	if !st.Running || st.IP == "" {
		return nil, fmt.Errorf("container %s isn't running", r.ContainerID)
	}
	target := &url.URL{Scheme: "http", Host: net.JoinHostPort(st.IP, strconv.Itoa(def.Port))}
	return &Session{
		ID: r.ID, Owner: r.Owner, IDE: r.IDE, ContainerID: r.ContainerID,
		Route:   proxy.Route{Target: target, StripPrefix: def.StripPrefix},
		Started: r.Created,
		cleanup: def.Cleanup,
	}, nil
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
