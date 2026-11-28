package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/launcher"
)

// hostImages is the host's images: present ones are there, others fail to pull.
type hostImages struct {
	mu      sync.Mutex
	present map[string]bool
}

func (h *hostImages) InspectImage(_ context.Context, ref string) (backend.Image, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.present[ref] {
		return backend.Image{}, backend.ErrImageNotPresent
	}
	return backend.Image{ID: "sha256:" + ref, Digest: "sha256:d"}, nil
}

func (h *hostImages) PullImage(context.Context, string) error {
	return errors.New("manifest unknown")
}

// catalogueEnv is newEnv with a running catalogue of entries; present are on the host.
func catalogueEnv(t *testing.T, entries []launcher.ImageEntry, present ...string) (*env, *launcher.Catalogue) {
	t.Helper()
	h := &hostImages{present: map[string]bool{}}
	for _, p := range present {
		h.present[p] = true
	}
	c := launcher.NewCatalogue(h, entries, launcher.CatalogueOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for {
		settled := true
		for _, im := range c.List() {
			settled = settled && im.State != launcher.ImagePulling
		}
		if settled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("catalogue never settled: %+v", c.List())
		}
		time.Sleep(5 * time.Millisecond)
	}
	return newEnvWith(t, c), c
}

// With no ready image for the IDE, Start says the image isn't available (not a server
// error), and starts nothing.
func TestStartWithoutAReadyImage(t *testing.T) {
	e, _ := catalogueEnv(t, []launcher.ImageEntry{{Name: "f", Title: "Fake image", Reference: "reg/fake:1", IDEs: []string{"fake"}}})
	b := e.browser()
	b.signIn("alice", "pw-a")
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}}, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "That image isn") {
		t.Errorf("start: %d %s", w.Code, w.Body.String())
	}
	if got := e.l.List("alice"); len(got) != 0 {
		t.Errorf("started %+v", got)
	}
}

// A ready image is what the session starts from.
func TestStartFromTheCatalogue(t *testing.T) {
	e, _ := catalogueEnv(t, []launcher.ImageEntry{{Name: "f", Title: "Fake image", Reference: "reg/fake:1", IDEs: []string{"fake"}}}, "reg/fake:1")
	b := e.browser()
	b.signIn("alice", "pw-a")
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}}, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	if got := e.l.List("alice"); len(got) != 1 || got[0].Image != "reg/fake:1" {
		t.Errorf("started %+v", got)
	}
}
