package launcher

import (
	"context"
	"errors"
	"github.com/gkroken/Atelier/internal/backend"
	"testing"
)

type reviewerInspectFailure struct {
	*fakeBackend
	fail bool
}

func (b *reviewerInspectFailure) Inspect(ctx context.Context, id string) (backend.State, error) {
	if b.fail {
		return backend.State{}, errors.New("temporary inspect service unavailable")
	}
	return b.fakeBackend.Inspect(ctx, id)
}
func TestReviewerReconcilePreservesSessionOnInspectFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "normal"
		if fail {
			name = "inspection unavailable"
		}
		t.Run(name, func(t *testing.T) {
			be, st := newFakeBackend(), NewMemStore()
			def, _ := ideServer(t, 200)
			s, err := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
			if err != nil {
				t.Fatal(err)
			}
			wrapped := &reviewerInspectFailure{be, fail}
			l := restarted(wrapped, st, def)
			err = l.Reconcile(context.Background())
			_, live := liveRecord(t, st, s.ID)
			if be.wasRemoved(s.ContainerID) || !live {
				t.Fatalf("valid session was destroyed: reconcile=%v removed=%v rowLive=%v endReason=%q", err, be.wasRemoved(s.ContainerID), live, st.EndReason(s.ID))
			}
			if !fail && len(l.List(alice.Name)) != 1 {
				t.Fatal("normal adoption failed")
			}
		})
	}
}

func TestReviewerReconcileKeepsStartingRowIfRemovalFails(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	id := "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := st.Begin(context.Background(), Record{ID: id, Owner: alice.Name, UID: alice.UID, IDE: def.Name, Image: def.Image}); err != nil {
		t.Fatal(err)
	}
	_, err := be.Create(context.Background(), backend.Spec{Image: def.Image, UID: alice.UID, GID: alice.GID, Home: backend.Mount{Source: alice.Home, Target: alice.Home}, Labels: map[string]string{SessionLabel: id, OwnerLabel: alice.Name}})
	if err != nil {
		t.Fatal(err)
	}
	be.removeErr = errors.New("temporary remove service unavailable")
	if err := restarted(be, st, def).Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, live := liveRecord(t, st, id)
	if !live {
		t.Fatalf("starting row ended while its container remains: containers=%d endReason=%q", be.live(), st.EndReason(id))
	}
}
