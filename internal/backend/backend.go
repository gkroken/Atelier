// Package backend is the launcher's only view of where session containers run (ADR-0003).
// The Docker implementation lives in internal/backend/docker; a Kubernetes one would be
// another implementation of Backend, not a change to the launcher.
//
// A Spec can only express what the invariants allow: one bind mount (the owner's home,
// ADR-0006), a non-root account ID (ADR-0005), and small files copied into the container
// before it starts. There is no field for extra mounts, published ports or privileges, so
// no caller can ask for them. Validate is called by every implementation before it touches
// the runtime.
package backend

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Errors every implementation returns (wrapped) so the launcher can tell cases apart.
var (
	// ErrImageNotPresent: the image is not on the host. Backends never pull on start
	// (ADR-0004); publishing an image is what pulls it.
	ErrImageNotPresent = errors.New("image not present on host")
	// ErrNotFound: no container with that ID.
	ErrNotFound = errors.New("container not found")
	// ErrInvalidSpec: the Spec breaks an invariant; nothing was created.
	ErrInvalidSpec = errors.New("invalid container spec")
)

// Spec describes one session container.
type Spec struct {
	// Name is the container name. Optional; must match nameRE when set.
	Name  string
	Image string
	// Entrypoint and Cmd override the image's; nil keeps the image's own.
	Entrypoint []string
	Cmd        []string
	// Env entries are "KEY=value".
	Env []string
	// UID and GID are the owner's real account IDs from the OS. Never 0.
	UID, GID int
	// Home is the owner's home folder: the only bind mount the container gets. Validate
	// checks only its shape; a backend that mounts host paths must also check, on the
	// host, that Source is a real directory owned by UID (the Docker backend does).
	Home Mount
	// Files are written into the container's filesystem after it is created and before
	// it starts (for example a passwd file naming only the owner). They are copies, not
	// mounts, and may not be under Home.Target: they would land in the real home
	// folder as root.
	Files []File
	// Labels are attached to the container, for finding Atelier's containers again.
	Labels map[string]string
	// CPUs and Memory (bytes) limit the container: its profile (ADR-0013). Zero is no
	// limit. Memory is a hard limit with no swap beyond it.
	CPUs   int
	Memory int64
}

// Mount is a host folder bind-mounted read-write into the container.
type Mount struct {
	Source string // absolute path on the host
	Target string // absolute path in the container
}

// File is a file copied into the container, owned by root.
type File struct {
	Path    string // absolute path in the container
	Mode    int64  // permission bits, e.g. 0o644
	Content []byte
}

// State is what Inspect reports about a container.
type State struct {
	Running  bool
	ExitCode int
	// IP is the container's address on its network, empty when it is not running.
	// Session ports are never published on the host; the proxy dials IP directly.
	IP string
	// Image is the ID of the image the container was created from ("sha256:..."):
	// what actually ran, whatever its tag points at later.
	Image string
}

// Container is one entry of List.
type Container struct {
	ID      string
	Labels  map[string]string
	Running bool
}

// Backend creates and controls session containers.
type Backend interface {
	// Create validates spec, checks the image is already present, creates the container
	// and copies spec.Files into it. It does not start it. Returns the container ID.
	Create(ctx context.Context, spec Spec) (string, error)
	Start(ctx context.Context, id string) error
	// Stop stops a running container, waiting up to timeout before killing it.
	// Stopping a container that is already stopped is not an error.
	Stop(ctx context.Context, id string, timeout time.Duration) error
	// Remove deletes the container (force-stopping it if needed). Files in the home
	// folder are untouched.
	Remove(ctx context.Context, id string) error
	Inspect(ctx context.Context, id string) (State, error)
	// List returns every container that carries the label (whatever its value),
	// running or not. Startup uses it to find the sessions a previous run left.
	List(ctx context.Context, label string) ([]Container, error)
	// Exec runs cmd in a running container, as the container's own user and with its
	// environment, and waits for it to end. It returns cmd's exit code. Used for an IDE
	// definition's cleanup, which must run as the session's account: Atelier's own
	// account can't delete the user's files.
	Exec(ctx context.Context, id string, cmd []string) (int, error)
}

// CPUReader is a Backend that can say how much CPU a container has used: what the
// idle timer averages (docs/design/idle.md). Optional: without it, or when a read
// fails, the launcher counts the session as busy and never suspends it for idling.
type CPUReader interface {
	// CPUTime is the container's cumulative CPU time since it last started.
	CPUTime(ctx context.Context, id string) (time.Duration, error)
}

// Usage is one reading of what a running container uses.
type Usage struct {
	CPU    time.Duration // cumulative CPU time since it last started
	Memory int64         // working set in bytes: in use, not counting reclaimable file cache
}

// OutputExecer is a Backend that can run a command in a container and return what it
// wrote to stdout (at most 1 MiB), as Exec does otherwise. Optional.
type OutputExecer interface {
	ExecOutput(ctx context.Context, id string, cmd []string) (code int, stdout []byte, err error)
}

// OutputReader is a Backend that can return the last lines a container wrote to its
// stdout and stderr (the IDE's log). Optional.
type OutputReader interface {
	Output(ctx context.Context, id string, lines int) ([]byte, error)
}

// UsageReader is a Backend that can read a container's CPU and memory in one call:
// what admins see on a session's details. Optional, like CPUReader.
type UsageReader interface {
	Usage(ctx context.Context, id string) (Usage, error)
}

var (
	nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	// imageRE allows the characters of a Docker image reference (registry/repo:tag or
	// @sha256:digest) and nothing that would change a URL it is placed in.
	imageRE = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9._/:@-]{0,254}$`)
)

// Image is what the host holds for an image reference.
type Image struct {
	// ID is the image's ID ("sha256:..."), what a container created now would run.
	ID string
	// Digest is the registry's digest for it ("sha256:..."), empty for an image that
	// was never pushed or pulled.
	Digest string
	// Size is the bytes it takes on the host, unpacked; 0 when unknown.
	Size int64
	// Created is when the image was built; zero when unknown.
	Created time.Time
}

// Images finds and pulls images. Only publishing an image uses it (ADR-0004): starting
// a session never pulls.
type Images interface {
	// InspectImage returns what the host has for ref, or ErrImageNotPresent.
	InspectImage(ctx context.Context, ref string) (Image, error)
	// PullImage pulls ref onto the host and returns once it is there, or with the
	// registry's error. ref must pass ValidImage and Pinned.
	PullImage(ctx context.Context, ref string) error
}

// ValidImage reports whether ref is an image reference a Spec may name.
func ValidImage(ref string) bool {
	return imageRE.MatchString(ref) && !strings.Contains(ref, "..") && !strings.Contains(ref, "//")
}

// Pinned reports whether ref names a tag or a digest. A pull of a reference without
// either fetches every tag of the repository, so PullImage refuses one.
func Pinned(ref string) bool {
	if i := strings.LastIndex(ref, "@"); i >= 0 {
		return strings.HasPrefix(ref[i+1:], "sha256:") && len(ref[i+1:]) == len("sha256:")+64
	}
	i := strings.LastIndex(ref, ":")
	return i > strings.LastIndex(ref, "/") && i < len(ref)-1
}

// Validate checks spec against the invariants. Every Backend calls it first.
// minMemory is the smallest memory limit Docker accepts (6 MiB).
const minMemory = 6 << 20

func Validate(spec Spec) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidSpec, fmt.Sprintf(format, a...))
	}
	if !ValidImage(spec.Image) {
		return bad("image reference %q", spec.Image)
	}
	if spec.Name != "" && !nameRE.MatchString(spec.Name) {
		return bad("container name %q", spec.Name)
	}
	if spec.UID <= 0 || spec.GID <= 0 {
		// 0 is root; negative IDs mean the lookup was never done.
		return bad("account ID %d:%d must be a real non-root user and group", spec.UID, spec.GID)
	}
	if err := absClean(spec.Home.Source, filepath.IsAbs, filepath.Clean); err != nil {
		return bad("home source: %v", err)
	}
	if spec.Home.Source == "/" {
		return bad("home source is the host root")
	}
	if err := absClean(spec.Home.Target, path.IsAbs, path.Clean); err != nil {
		return bad("home target: %v", err)
	}
	if spec.Home.Target == "/" {
		return bad("home target is the container root")
	}
	if spec.CPUs < 0 || spec.Memory < 0 {
		return bad("negative limits %d CPUs, %d bytes", spec.CPUs, spec.Memory)
	}
	if spec.Memory > 0 && spec.Memory < minMemory {
		return bad("memory limit %d bytes is below Docker's minimum", spec.Memory)
	}
	for _, f := range spec.Files {
		if err := absClean(f.Path, path.IsAbs, path.Clean); err != nil || f.Path == "/" {
			return bad("file path %q", f.Path)
		}
		if f.Path == spec.Home.Target || strings.HasPrefix(f.Path, spec.Home.Target+"/") {
			return bad("file %s is inside the home folder %s", f.Path, spec.Home.Target)
		}
		if f.Mode&^0o777 != 0 {
			return bad("file %s: mode %o has more than permission bits", f.Path, f.Mode)
		}
	}
	return nil
}

func absClean(p string, isAbs func(string) bool, clean func(string) string) error {
	if p == "" {
		return errors.New("empty")
	}
	if !isAbs(p) {
		return fmt.Errorf("%q is not absolute", p)
	}
	if clean(p) != p {
		return fmt.Errorf("%q is not clean (want %q)", p, clean(p))
	}
	return nil
}
