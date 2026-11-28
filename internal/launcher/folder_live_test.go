package launcher

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend/docker"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/proxy"
)

// folderSession starts def in the folder "projects/thesis" of a scratch home, through
// the launcher and proxy, for the live folder tests.
func folderSession(t *testing.T, def ide.Definition, netName string) (front string, s *Session, acct Account, be *docker.Backend) {
	t.Helper()
	acct = liveAccount(t)
	if err := os.MkdirAll(filepath.Join(acct.Home, "projects", "thesis"), 0o755); err != nil {
		t.Fatal(err)
	}
	be = docker.New(docker.DefaultSocket, netName, "")
	t.Cleanup(func() { removeNetwork(netName) })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	l := New(be, headerIdentify, Options{Logger: quiet, Store: NewMemStore(), HealthTimeout: 2 * time.Minute})
	srv := httptest.NewServer(proxy.New(l, proxy.Options{Logger: quiet}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	s, err := l.StartWith(ctx, acct, def, StartOptions{Folder: "~/projects/thesis"})
	if err != nil {
		t.Fatalf("Start %s: %v", def.Name, err)
	}
	t.Cleanup(func() { _ = l.Quit(context.Background(), acct.Name, s.ID) })
	return srv.URL, s, acct, be
}

// R starts in the session's folder, and the image's own RStudio configuration still
// applies: rserver.conf and the rest are as the image has them, and rsession.conf keeps
// the image's lines, with only the working directory set (atelier-849dd77-F1).
//
//	ATELIER_DOCKER_LIVE=1 scripts/test.sh -run TestLiveFolder ./internal/launcher/
func TestLiveFolderRStudio(t *testing.T) {
	front, s, acct, be := folderSession(t, ide.RStudio, "atelier-live-folder-rs-net")
	for what, check := range map[string]string{
		"the image's config isn't all copied": `cd /etc/rstudio && find . -type f -readable ! -name rsession.conf | { n=0; while read -r f; do cmp -s "$f" "/tmp/rstudio/conf/$f" || exit 1; n=$((n+1)); done; [ "$n" -gt 0 ]; }`,
		"an image rsession.conf line is lost": `[ ! -f /etc/rstudio/rsession.conf ] || grep -v '^[[:space:]]*session-default-working-dir' /etc/rstudio/rsession.conf | grep -vxFf /tmp/rstudio/conf/rsession.conf | grep -q . && exit 1 || exit 0`,
		"the folder line is missing":          `grep -qxF "session-default-working-dir=$ATELIER_FOLDER" /tmp/rstudio/conf/rsession.conf`,
	} {
		if code, err := be.Exec(context.Background(), s.ContainerID, []string{"/bin/sh", "-c", check}); err != nil || code != 0 {
			t.Errorf("%s: exit %d, %v", what, code, err)
		}
	}
	r := connect(t, front, s.ID, acct.Name)
	r.run(`writeLines(getwd(), file.path(Sys.getenv("HOME"), "wd"))`)
	if got, want := waitFile(t, filepath.Join(acct.Home, "wd")), filepath.Join(acct.Home, "projects", "thesis"); got != want {
		t.Errorf("R's working directory is %q, want %q", got, want)
	}
}

// JupyterLab's file browser opens in the folder, with the home as its root.
func TestLiveFolderJupyterLab(t *testing.T) {
	front, s, acct, _ := folderSession(t, ide.JupyterLab, "atelier-live-folder-jl-net")
	resp, err := browser(t, acct.Name).Get(front + "/s/" + s.ID + "/lab")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), `"preferredPath": "projects/thesis"`) {
		i := strings.Index(string(page), "preferred")
		t.Errorf("no preferred path in the page config: %.200s", string(page)[max(i, 0):])
	}
}

// code-server opens the folder: it redirects / to ?folder=<the folder>.
func TestLiveFolderCodeServer(t *testing.T) {
	front, s, acct, _ := folderSession(t, ide.CodeServer, "atelier-live-folder-cs-net")
	resp, err := browser(t, acct.Name).Get(front + "/s/" + s.ID + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want := filepath.Join(acct.Home, "projects", "thesis")
	if got := resp.Request.URL.Query().Get("folder"); got != want {
		t.Errorf("code-server opened %q (%s), want %q", got, resp.Request.URL, want)
	}
}

// A folder that isn't there fails the start with ErrNoFolder, quickly, and leaves no
// container.
func TestLiveFolderMissing(t *testing.T) {
	acct := liveAccount(t)
	const netName = "atelier-live-folder-missing-net"
	be := docker.New(docker.DefaultSocket, netName, "")
	t.Cleanup(func() { removeNetwork(netName) })
	l := New(be, headerIdentify, Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: NewMemStore()})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	before, err := be.List(ctx, SessionLabel)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := l.StartWith(ctx, acct, ide.RStudio, StartOptions{Folder: "nope"}); !errors.Is(err, ErrNoFolder) {
		t.Fatalf("start: %v", err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %v to notice", took)
	}
	if cs, err := be.List(ctx, SessionLabel); err != nil || len(cs) != len(before) {
		t.Errorf("containers before %d, after %v %v", len(before), cs, err)
	}
}
