package launcher

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend/docker"
	"github.com/gkroken/Atelier/internal/ide"
)

// Quitting a session in use leaves no per-session folder in the home
// (atelier-bd91334-N1). A connected RStudio writes to its folder (monitored/) while it
// runs; a loop in the container stands in for that at 50 Hz, so the race between the
// cleanup's rm and the container's removal shows every time, not only when rsession
// happens to write in that window. The loop needs no browser and no network.
//
//	ATELIER_DOCKER_LIVE=1 scripts/test.sh -run TestLiveQuitLeavesNoFolder ./internal/launcher/
func TestLiveQuitLeavesNoFolder(t *testing.T) {
	acct := liveAccount(t)
	netName := "atelier-live-quit-net"
	be := docker.New(docker.DefaultSocket, netName, "")
	t.Cleanup(func() { removeNetwork(netName) })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	l := New(be, headerIdentify, Options{Logger: quiet, Store: NewMemStore(), HealthTimeout: 2 * time.Minute})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	s, err := l.Start(ctx, acct, ide.RStudio, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Quit(context.Background(), acct.Name, s.ID) })
	dir := filepath.Join(acct.Home, ".local/share/rstudio/atelier", s.ID)
	writer := `nohup sh -c 'while :; do mkdir -p "$0/monitored"; sleep 0.02; done' "` + dir + `" >/dev/null 2>&1 &`
	if code, err := be.Exec(ctx, s.ContainerID, []string{"/bin/sh", "-c", writer}); err != nil || code != 0 {
		t.Fatalf("start the writer: %d %v", code, err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the session's folder isn't there before the quit: %v", err)
	}
	if err := l.Quit(ctx, acct.Name, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		entries, _ := os.ReadDir(dir)
		t.Errorf("the session's folder is still in the home after Quit (%v; %d entries)", err, len(entries))
	}
}
