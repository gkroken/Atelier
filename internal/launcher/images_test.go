package launcher

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
)

// fakeImages is a host's images. Pulls of refs in fail fail with that text; a pull
// blocks while gate is set, until it is closed.
type fakeImages struct {
	mu      sync.Mutex
	present map[string]bool
	fail    map[string]string
	pulls   []string
	gate    chan struct{}
	down    bool // InspectImage fails as if Docker didn't answer
}

// fakeBuilt is when every fake image was built.
var fakeBuilt = time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)

func newFakeImages(present ...string) *fakeImages {
	f := &fakeImages{present: map[string]bool{}, fail: map[string]string{}}
	for _, p := range present {
		f.present[p] = true
	}
	return f
}

func (f *fakeImages) InspectImage(_ context.Context, ref string) (backend.Image, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return backend.Image{}, errors.New("connection refused")
	}
	if !f.present[ref] {
		return backend.Image{}, backend.ErrImageNotPresent
	}
	return backend.Image{ID: "sha256:id-" + ref, Digest: "sha256:dig-" + ref, Size: int64(len(ref)) << 30, Created: fakeBuilt}, nil
}

func (f *fakeImages) PullImage(ctx context.Context, ref string) error {
	f.mu.Lock()
	f.pulls = append(f.pulls, ref)
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if msg, ok := f.fail[ref]; ok {
		return errors.New(msg)
	}
	f.present[ref] = true
	return nil
}

func (f *fakeImages) pulled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pulls...)
}

type memPulls struct {
	mu   sync.Mutex
	recs []PullRecord
	past []PullRecord
}

func (m *memPulls) Pulls(context.Context) ([]PullRecord, error) { return m.past, nil }
func (m *memPulls) SavePull(_ context.Context, r PullRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recs = append(m.recs, r)
	return nil
}

var testEntries = []ImageEntry{
	{Name: "r", Title: "R 4.5", Reference: "reg/r:1", IDEs: []string{"rstudio", "code-server"}},
	{Name: "py", Title: "Python", Reference: "reg/py:1", IDEs: []string{"jupyterlab", "code-server"}},
	{Name: "bad", Title: "Broken", Reference: "reg/bad:1", IDEs: []string{"rstudio"}},
}

// waitFor polls the catalogue until cond holds, failing after 5 s.
func waitFor(t *testing.T, c *Catalogue, what string, cond func(map[string]Image) bool) map[string]Image {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		by := map[string]Image{}
		for _, im := range c.List() {
			by[im.Name] = im
		}
		if cond(by) {
			return by
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %+v", what, by)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// newCatalogue is NewCatalogue logging nowhere.
func newCatalogue(be backend.Images, entries []ImageEntry, o CatalogueOptions) *Catalogue {
	o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewCatalogue(be, entries, o)
}

func runCatalogue(t *testing.T, c *Catalogue) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

// At start, a present image is ready at once; absent ones are pulled one at a time in
// configuration order; a pull that fails leaves the image failed with the error, and
// only ready images are offered or chosen.
func TestCataloguePullsOnPublish(t *testing.T) {
	f := newFakeImages("reg/py:1")
	f.fail["reg/bad:1"] = "manifest unknown"
	f.gate = make(chan struct{})
	rec, st := &recorder{}, &memPulls{}
	c := newCatalogue(f, testEntries, CatalogueOptions{Audit: rec, Store: st})
	if got := c.Ready("code-server"); len(got) != 0 {
		t.Fatalf("before Run, offered %+v", got)
	}
	runCatalogue(t, c)
	by := waitFor(t, c, "py ready, r pulling", func(by map[string]Image) bool {
		return by["py"].State == ImageReady && by["r"].State == ImagePulling && !by["r"].Since.IsZero()
	})
	if by["bad"].State != ImagePulling || !by["bad"].Since.IsZero() {
		t.Errorf("bad while r pulls: %+v, want pulling and waiting", by["bad"])
	}
	if got := c.Ready("code-server"); len(got) != 1 || got[0].Name != "py" {
		t.Errorf("Ready(code-server) while r pulls = %+v, want py only", got)
	}
	if _, err := c.Choose("rstudio", ""); !errors.Is(err, ErrImage) {
		t.Errorf("Choose(rstudio) with nothing ready: %v, want ErrImage", err)
	}
	close(f.gate)
	by = waitFor(t, c, "r ready, bad failed", func(by map[string]Image) bool {
		return by["r"].State == ImageReady && by["bad"].State == ImageFailed
	})
	if !strings.Contains(by["bad"].Error, "manifest unknown") || !by["bad"].Retryable() || by["r"].Retryable() {
		t.Errorf("bad = %+v", by["bad"])
	}
	if by["r"].Pulled.IsZero() || by["r"].Digest != "sha256:dig-reg/r:1" || !by["py"].Pulled.IsZero() {
		t.Errorf("pulled times: r %+v, py %+v", by["r"], by["py"])
	}
	// Size and build date, as Docker reported them: for one pulled and one found on
	// the host; none for one that failed.
	if by["r"].Size != 7<<30 || !by["r"].Built.Equal(fakeBuilt) || by["py"].Size != 8<<30 || !by["py"].Built.Equal(fakeBuilt) || by["bad"].Size != 0 || !by["bad"].Built.IsZero() {
		t.Errorf("sizes and build dates: r %+v, py %+v, bad %+v", by["r"], by["py"], by["bad"])
	}
	if got := f.pulled(); strings.Join(got, " ") != "reg/r:1 reg/bad:1" {
		t.Errorf("pulls = %v, want r then bad, and never py", got)
	}
	if got := c.Ready("code-server"); len(got) != 2 || got[0].Name != "r" || got[1].Name != "py" {
		t.Errorf("Ready(code-server) = %+v, want r, py in configuration order", got)
	}
	for _, tc := range []struct{ ide, name, want string }{
		{"code-server", "", "r"}, {"code-server", "py", "py"}, {"rstudio", "", "r"}, {"jupyterlab", "", "py"},
	} {
		if im, err := c.Choose(tc.ide, tc.name); err != nil || im.Name != tc.want {
			t.Errorf("Choose(%s, %q) = %v, %v; want %s", tc.ide, tc.name, im.Name, err, tc.want)
		}
	}
	for _, tc := range []struct{ ide, name string }{
		{"jupyterlab", "r"}, // r doesn't provide JupyterLab
		{"rstudio", "bad"},  // failed
		{"rstudio", "nope"}, // not in the catalogue
		{"positron", ""},    // no image for it
	} {
		if _, err := c.Choose(tc.ide, tc.name); !errors.Is(err, ErrImage) {
			t.Errorf("Choose(%s, %q): %v, want ErrImage", tc.ide, tc.name, err)
		}
	}
	var kinds []string
	for _, e := range rec.events {
		kinds = append(kinds, e.Kind+":"+e.Detail["image"])
	}
	want := "image_pull_start:r image_ready:py image_pull_start:bad image_ready:r image_pull_failed:bad"
	if strings.Join(kinds, " ") != want {
		t.Errorf("events %v\nwant %s", kinds, want)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var saved []string
	for _, r := range st.recs {
		saved = append(saved, r.Reference+":"+string(r.State))
	}
	if strings.Join(saved, " ") != "reg/r:1:pulling reg/r:1:ready reg/bad:1:pulling reg/bad:1:failed" {
		t.Errorf("saved %v", saved)
	}
}

// Retry works only on failed or missing images, records the admin, and pulls again.
func TestCatalogueRetry(t *testing.T) {
	f := newFakeImages("reg/r:1", "reg/py:1")
	f.fail["reg/bad:1"] = "registry unavailable"
	rec := &recorder{}
	c := newCatalogue(f, testEntries, CatalogueOptions{Audit: rec})
	runCatalogue(t, c)
	waitFor(t, c, "bad failed", func(by map[string]Image) bool { return by["bad"].State == ImageFailed })
	if err := c.Retry("knut", "r"); !errors.Is(err, ErrNotRetryable) {
		t.Errorf("retry of a ready image: %v, want ErrNotRetryable", err)
	}
	if err := c.Retry("knut", "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("retry of an unknown image: %v, want ErrNotFound", err)
	}
	f.mu.Lock()
	delete(f.fail, "reg/bad:1")
	f.mu.Unlock()
	if err := c.Retry("knut", "bad"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, c, "bad ready", func(by map[string]Image) bool { return by["bad"].State == ImageReady })
	found := false
	for _, e := range rec.events {
		if e.Kind == audit.ImagePullRetry && e.Actor == "knut" && e.Detail["image"] == "bad" && e.Detail["reference"] == "reg/bad:1" {
			found = true
		}
	}
	if !found {
		t.Errorf("no retry event naming knut: %+v", rec.events)
	}
	if got := f.pulled(); strings.Join(got, " ") != "reg/bad:1 reg/bad:1" {
		t.Errorf("pulls = %v", got)
	}
}

// A ready image removed from the host shows as missing at the next check (and stops
// being offered); one put back by hand shows as ready; Docker not answering changes
// nothing.
func TestCatalogueRecheck(t *testing.T) {
	f := newFakeImages("reg/r:1", "reg/py:1")
	f.fail["reg/bad:1"] = "denied"
	rec := &recorder{}
	c := newCatalogue(f, testEntries, CatalogueOptions{Audit: rec})
	c.recheck = 10 * time.Millisecond
	runCatalogue(t, c)
	waitFor(t, c, "bad failed", func(by map[string]Image) bool { return by["bad"].State == ImageFailed })
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	if im, _ := c.Get("r"); im.State != ImageReady {
		t.Errorf("Docker down: r = %+v, want still ready", im)
	}
	f.mu.Lock()
	f.down = false
	delete(f.present, "reg/r:1")
	f.present["reg/bad:1"] = true
	f.mu.Unlock()
	waitFor(t, c, "r missing, bad ready", func(by map[string]Image) bool {
		return by["r"].State == ImageMissing && by["bad"].State == ImageReady
	})
	if im, _ := c.Get("r"); !im.Retryable() {
		t.Error("missing image not retryable")
	}
	if got := c.Ready("rstudio"); len(got) != 1 || got[0].Name != "bad" {
		t.Errorf("Ready(rstudio) = %+v", got)
	}
}

// Docker not answering at start: the image is failed with that reason, not pulled.
func TestCatalogueDockerDownAtStart(t *testing.T) {
	f := newFakeImages()
	f.down = true
	c := newCatalogue(f, testEntries[:1], CatalogueOptions{})
	runCatalogue(t, c)
	by := waitFor(t, c, "r failed", func(by map[string]Image) bool { return by["r"].State == ImageFailed })
	if !strings.Contains(by["r"].Error, "Docker didn't answer") || len(f.pulled()) != 0 {
		t.Errorf("r = %+v, pulls %v", by["r"], f.pulled())
	}
}

// The last successful pull's time is read back at start.
func TestCatalogueKeepsPullTime(t *testing.T) {
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	st := &memPulls{past: []PullRecord{{Reference: "reg/r:1", State: ImageFailed, Digest: "sha256:x", At: at}}}
	c := newCatalogue(newFakeImages("reg/r:1"), testEntries[:1], CatalogueOptions{Store: st})
	runCatalogue(t, c)
	by := waitFor(t, c, "r ready", func(by map[string]Image) bool { return by["r"].State == ImageReady })
	if !by["r"].Pulled.Equal(at) {
		t.Errorf("Pulled = %v, want %v", by["r"].Pulled, at)
	}
}

// Start uses the catalogue: the chosen image's reference reaches the container and
// the row; an image that isn't ready or doesn't provide the IDE is refused before
// anything is created; an image gone from the host marks it missing.
func TestStartUsesTheCatalogue(t *testing.T) {
	be := newFakeBackend()
	st := NewMemStore()
	l := newLauncherWith(be, st)
	f := newFakeImages("reg/r:1", "reg/py:1")
	f.fail["reg/bad:1"] = "denied"
	c := newCatalogue(f, testEntries, CatalogueOptions{})
	runCatalogue(t, c)
	waitFor(t, c, "bad failed", func(by map[string]Image) bool { return by["bad"].State == ImageFailed })
	l.opts.Images = c
	def, _ := ideServer(t, 200)
	def.Name = "code-server"
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	ctx := context.Background()

	s, err := l.StartWith(ctx, alice, def, StartOptions{Image: "py"})
	if err != nil {
		t.Fatal(err)
	}
	if be.specs[s.ContainerID].Image != "reg/py:1" || s.Image != "reg/py:1" {
		t.Errorf("container image %q, session image %q; want reg/py:1", be.specs[s.ContainerID].Image, s.Image)
	}
	recs, _ := st.Live(ctx)
	for _, r := range recs {
		if r.ID == s.ID && r.Image != "reg/py:1" {
			t.Errorf("row image %q", r.Image)
		}
	}
	s2, err := l.StartWith(ctx, alice, def, StartOptions{})
	if err != nil || s2.Image != "reg/r:1" {
		t.Errorf("default image: %+v, %v; want the first ready, reg/r:1", s2, err)
	}
	created := len(be.specs)
	for _, name := range []string{"bad", "nope"} {
		if _, err := l.StartWith(ctx, alice, def, StartOptions{Image: name}); !errors.Is(err, ErrImage) {
			t.Errorf("image %q: %v, want ErrImage", name, err)
		}
	}
	def.Name = "jupyterlab"
	if _, err := l.StartWith(ctx, alice, def, StartOptions{Image: "r"}); !errors.Is(err, ErrImage) {
		t.Errorf("r for jupyterlab: %v, want ErrImage", err)
	}
	if len(be.specs) != created {
		t.Errorf("a refused start created a container")
	}
	def.Name = "code-server"
	be.mu.Lock()
	be.absent = map[string]bool{"reg/r:1": true}
	be.mu.Unlock()
	if _, err := l.StartWith(ctx, alice, def, StartOptions{Image: "r"}); !errors.Is(err, ErrImage) || !errors.Is(err, backend.ErrImageNotPresent) {
		t.Errorf("image gone: %v, want ErrImage and ErrImageNotPresent", err)
	}
	if im, _ := c.Get("r"); im.State != ImageMissing {
		t.Errorf("r after a start found it gone: %+v, want missing", im)
	}
}
