package launcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
)

// ImageEntry is one image of the catalogue, as configured (ADR-0014, D4).
type ImageEntry struct {
	Name        string
	Title       string
	Description string
	Reference   string
	IDEs        []string
}

// Provides says whether the image provides the IDE.
func (e ImageEntry) Provides(ide string) bool {
	for _, n := range e.IDEs {
		if n == ide {
			return true
		}
	}
	return false
}

// ImageState is where an image stands on this host.
type ImageState string

// Image states (ui-spec §6.3). Only Ready images are offered to users.
const (
	ImagePulling ImageState = "pulling"
	ImageReady   ImageState = "ready"
	ImageFailed  ImageState = "failed"
	// ImageMissing: it was ready, and is no longer on the host.
	ImageMissing ImageState = "missing"
)

// Image is a catalogue entry and its state now.
type Image struct {
	ImageEntry
	State ImageState
	// Since is when it entered State. For Pulling, zero while it waits for another
	// image's pull to finish.
	Since time.Time
	// Error is why the last pull failed, as the registry or Docker said it.
	Error string
	// Digest is the registry digest of what is on the host, when known.
	Digest string
	// Pulled is when Atelier last pulled it; zero if it was already on the host.
	Pulled time.Time
	// Size is the bytes it takes on the host and Built when it was built, as Docker
	// last reported them for a ready image; 0 and zero when unknown.
	Size  int64
	Built time.Time
}

// Retryable says whether an admin may retry the pull (D5): failed or missing only.
func (im Image) Retryable() bool { return im.State == ImageFailed || im.State == ImageMissing }

// PullRecord is an image's pull, kept across restarts. Saved: the attempt's state
// and when. Read back: the latest attempt's state and error, and At and Digest of the
// last successful pull (zero and empty if none).
type PullRecord struct {
	Reference string
	State     ImageState // pulling, ready or failed
	Digest    string
	Error     string
	At        time.Time
}

// PullStore keeps PullRecords (the image_pulls table).
type PullStore interface {
	Pulls(ctx context.Context) ([]PullRecord, error)
	SavePull(ctx context.Context, r PullRecord) error
}

// Errors from the catalogue.
var (
	// ErrImage: the chosen image doesn't exist, isn't ready, or doesn't provide the IDE.
	ErrImage = errors.New("image not available")
	// ErrNotRetryable: only a failed or missing image's pull can be retried.
	ErrNotRetryable = errors.New("image is not failed or missing")
)

// Default timings of the catalogue.
const (
	// pullTimeout bounds one pull; a stuck registry then fails, and can be retried.
	pullTimeout = 30 * time.Minute
	// recheckEvery is how often images are looked for on the host: a ready image that
	// went shows as missing, and a failed one an admin pulled by hand as ready.
	recheckEvery  = time.Minute
	dockerTimeout = 30 * time.Second
)

// Catalogue holds the published images and pulls them (ADR-0004): every image absent
// from the host when Atelier starts is pulled, one at a time in configuration order, so
// the first images are offered soonest. Starting a session never pulls.
type Catalogue struct {
	be      backend.Images
	store   PullStore // nil: nothing kept
	audit   audit.Recorder
	log     *slog.Logger
	builtIn bool

	recheck time.Duration
	now     func() time.Time

	mu     sync.Mutex
	images []*Image // configuration order
	queue  []string // names waiting to be pulled, in order
	wake   chan struct{}
}

// CatalogueOptions are a Catalogue's collaborators.
type CatalogueOptions struct {
	Store  PullStore
	Audit  audit.Recorder
	Logger *slog.Logger
	// BuiltIn: the entries are the built-in defaults, because the file lists none.
	BuiltIn bool
}

// NewCatalogue returns a catalogue of entries. Until Run has looked at the host, every
// image is Pulling (not yet offered).
func NewCatalogue(be backend.Images, entries []ImageEntry, o CatalogueOptions) *Catalogue {
	if o.Audit == nil {
		o.Audit = audit.Nop{}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	c := &Catalogue{be: be, store: o.Store, audit: o.Audit, log: o.Logger, builtIn: o.BuiltIn,
		recheck: recheckEvery, now: time.Now, wake: make(chan struct{}, 1)}
	for _, e := range entries {
		c.images = append(c.images, &Image{ImageEntry: e, State: ImagePulling})
	}
	return c
}

// BuiltIn says whether the catalogue is the built-in one.
func (c *Catalogue) BuiltIn() bool { return c.builtIn }

// Run looks for every image on the host, queues the absent ones for pulling, and then
// pulls and rechecks until ctx ends.
func (c *Catalogue) Run(ctx context.Context) {
	last := map[string]PullRecord{}
	if c.store != nil {
		sctx, cancel := context.WithTimeout(ctx, storeTimeout)
		recs, err := c.store.Pulls(sctx)
		cancel()
		if err != nil {
			c.log.Warn("images: can't read past pulls; pull times start afresh", "err", err)
		}
		for _, r := range recs {
			last[r.Reference] = r
		}
	}
	for _, im := range c.List() {
		ictx, cancel := context.WithTimeout(ctx, dockerTimeout)
		got, err := c.be.InspectImage(ictx, im.Reference)
		cancel()
		c.mu.Lock()
		p := c.find(im.Name)
		if r, ok := last[im.Reference]; ok && !r.At.IsZero() {
			p.Pulled = r.At
		}
		c.mu.Unlock()
		switch {
		case err == nil:
			c.set(im.Name, ImageReady, "", got)
		case errors.Is(err, backend.ErrImageNotPresent):
			c.enqueue(im.Name, "published")
		default:
			c.fail(ctx, im.Name, fmt.Sprintf("Docker didn't answer: %v", err))
		}
	}
	tick := time.NewTicker(c.recheck)
	defer tick.Stop()
	for {
		if name, ok := c.next(); ok {
			c.pull(ctx, name)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		case <-tick.C:
			c.recheckAll(ctx)
		}
	}
}

// List returns every image, in configuration order.
func (c *Catalogue) List() []Image {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Image, len(c.images))
	for i, im := range c.images {
		out[i] = *im
		out[i].IDEs = append([]string(nil), im.IDEs...)
	}
	return out
}

// Get returns one image by name.
func (c *Catalogue) Get(name string) (Image, bool) {
	for _, im := range c.List() {
		if im.Name == name {
			return im, true
		}
	}
	return Image{}, false
}

// Ready returns the Ready images that provide ide, in configuration order.
func (c *Catalogue) Ready(ide string) []Image {
	var out []Image
	for _, im := range c.List() {
		if im.State == ImageReady && im.Provides(ide) {
			out = append(out, im)
		}
	}
	return out
}

// Choose is the image a session of ide starts from: name if it is Ready and provides
// ide, or with name empty the first such image. Anything else is ErrImage.
func (c *Catalogue) Choose(ide, name string) (Image, error) {
	ready := c.Ready(ide)
	for _, im := range ready {
		if name == "" || im.Name == name {
			return im, nil
		}
	}
	if name == "" {
		return Image{}, fmt.Errorf("%w: no image for %s is ready", ErrImage, ide)
	}
	return Image{}, fmt.Errorf("%w: %q is not a ready image for %s", ErrImage, name, ide)
}

// Retry queues a failed or missing image's pull again (D5), for actor. Callers check
// that actor is an administrator (Launcher.RetryImage does).
func (c *Catalogue) Retry(actor, name string) error {
	c.mu.Lock()
	im := c.find(name)
	if im == nil {
		c.mu.Unlock()
		return ErrNotFound
	}
	if !im.Retryable() {
		c.mu.Unlock()
		return ErrNotRetryable
	}
	ref := im.Reference
	c.mu.Unlock()
	c.audit.Record(audit.Event{Kind: audit.ImagePullRetry, Actor: actor, Detail: map[string]string{"image": name, "reference": ref}})
	c.enqueue(name, "retry")
	return nil
}

// Missing marks the image with reference ref missing, when a start found it gone.
func (c *Catalogue) Missing(ref string) {
	c.mu.Lock()
	var name string
	for _, im := range c.images {
		if im.Reference == ref && im.State == ImageReady {
			name = im.Name
		}
	}
	c.mu.Unlock()
	if name != "" {
		c.gone(name)
	}
}

func (c *Catalogue) find(name string) *Image {
	for _, im := range c.images {
		if im.Name == name {
			return im
		}
	}
	return nil
}

// set moves an image to state, recording an event when it becomes ready. host is what
// Docker reported for a ready image (empty otherwise): its digest, size and build date.
func (c *Catalogue) set(name string, state ImageState, errText string, host backend.Image) {
	digest := host.Digest
	c.mu.Lock()
	im := c.find(name)
	if im == nil {
		c.mu.Unlock()
		return
	}
	changed := im.State != state
	if changed || state == ImagePulling {
		im.Since = c.now()
	}
	im.State, im.Error = state, errText
	if digest != "" {
		im.Digest = digest
	}
	if state == ImageReady && host.ID != "" {
		im.Size, im.Built = host.Size, host.Created
	}
	ref := im.Reference
	c.mu.Unlock()
	if state == ImageReady && changed {
		c.audit.Record(audit.Event{Kind: audit.ImageReady, Detail: map[string]string{"image": name, "reference": ref, "digest": digest}})
	}
}

func (c *Catalogue) gone(name string) {
	c.mu.Lock()
	im := c.find(name)
	if im == nil || im.State != ImageReady {
		c.mu.Unlock()
		return
	}
	im.State, im.Since, im.Error = ImageMissing, c.now(), ""
	ref := im.Reference
	c.mu.Unlock()
	c.log.Warn("images: an image is no longer on the host; suspended sessions using it can't resume until it is pulled again", "image", name, "reference", ref)
	c.audit.Record(audit.Event{Kind: audit.ImageMissing, Detail: map[string]string{"image": name, "reference": ref}})
}

// enqueue marks the image Pulling (waiting) and queues it once.
func (c *Catalogue) enqueue(name, why string) {
	c.mu.Lock()
	im := c.find(name)
	if im == nil {
		c.mu.Unlock()
		return
	}
	for _, q := range c.queue {
		if q == name {
			c.mu.Unlock()
			return
		}
	}
	im.State, im.Since, im.Error = ImagePulling, time.Time{}, ""
	c.queue = append(c.queue, name)
	ref := im.Reference
	c.mu.Unlock()
	c.audit.Record(audit.Event{Kind: audit.ImagePullStart, Detail: map[string]string{"image": name, "reference": ref, "why": why}})
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Catalogue) next() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) == 0 {
		return "", false
	}
	name := c.queue[0]
	c.queue = c.queue[1:]
	if im := c.find(name); im != nil {
		im.Since = c.now() // started now
	}
	return name, true
}

func (c *Catalogue) pull(ctx context.Context, name string) {
	im, ok := c.Get(name)
	if !ok {
		return
	}
	c.save(ctx, PullRecord{Reference: im.Reference, State: ImagePulling, At: c.now()})
	c.log.Info("images: pulling", "image", name, "reference", im.Reference)
	pctx, cancel := context.WithTimeout(ctx, pullTimeout)
	err := c.be.PullImage(pctx, im.Reference)
	cancel()
	if ctx.Err() != nil {
		return // shutting down: the next start looks again
	}
	var got backend.Image
	if err == nil {
		// The pull's stream can end without an error and without the image (a daemon
		// restart): only an image the host now has counts as ready.
		ictx, cancel := context.WithTimeout(ctx, dockerTimeout)
		got, err = c.be.InspectImage(ictx, im.Reference)
		cancel()
	}
	if err != nil {
		c.fail(ctx, name, err.Error())
		return
	}
	at := c.now()
	c.mu.Lock()
	if p := c.find(name); p != nil {
		p.Pulled = at
	}
	c.mu.Unlock()
	c.set(name, ImageReady, "", got)
	c.save(ctx, PullRecord{Reference: im.Reference, State: ImageReady, Digest: got.Digest, At: at})
	c.log.Info("images: ready", "image", name, "reference", im.Reference, "digest", got.Digest)
}

func (c *Catalogue) fail(ctx context.Context, name, errText string) {
	im, ok := c.Get(name)
	if !ok {
		return
	}
	c.set(name, ImageFailed, errText, backend.Image{})
	c.save(ctx, PullRecord{Reference: im.Reference, State: ImageFailed, Error: errText, At: c.now()})
	c.log.Warn("images: pull failed; users can't start sessions from this image", "image", name, "reference", im.Reference, "err", errText)
	c.audit.Record(audit.Event{Kind: audit.ImagePullFailed, Detail: map[string]string{"image": name, "reference": im.Reference, "error": errText}})
}

// recheckAll looks for ready, failed and missing images on the host. A ready one that
// went is missing; a failed or missing one that is back (pulled by hand) is ready.
// Docker not answering changes nothing.
func (c *Catalogue) recheckAll(ctx context.Context) {
	for _, im := range c.List() {
		if im.State == ImagePulling {
			continue
		}
		ictx, cancel := context.WithTimeout(ctx, dockerTimeout)
		got, err := c.be.InspectImage(ictx, im.Reference)
		cancel()
		switch {
		case err == nil && im.State != ImageReady:
			c.set(im.Name, ImageReady, "", got)
		case errors.Is(err, backend.ErrImageNotPresent) && im.State == ImageReady:
			c.gone(im.Name)
		}
	}
}

func (c *Catalogue) save(ctx context.Context, r PullRecord) {
	if c.store == nil {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if err := c.store.SavePull(sctx, r); err != nil {
		c.log.Warn("images: can't record the pull", "reference", r.Reference, "err", err)
	}
}
