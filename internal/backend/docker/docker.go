// Package docker implements backend.Backend against the Docker Engine API over its unix
// socket, using only the standard library. It is the only package that talks to Docker
// (ADR-0003); the socket is root-equivalent, so nothing else should hold it.
package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
)

// APIVersion is the Engine API version requested. 1.44 is Docker 25 and later.
const APIVersion = "v1.44"

// DefaultSocket is where the Docker daemon listens on a standard Linux install.
const DefaultSocket = "/var/run/docker.sock"

// DefaultNetwork is the bridge network every session container joins (ADR-0015).
const DefaultNetwork = "atelier-sessions"

// iccOption is the bridge driver option that, set to "false", drops traffic between
// containers on the same bridge. The host can still reach every container, which is how
// the proxy dials them.
const iccOption = "com.docker.network.bridge.enable_icc"

// bridgeOption names the session network's Linux bridge, so the host firewall can
// name it too (deploy/firewall, ADR-0015). Without it Docker names the bridge
// br-<network ID>, which changes whenever the network is made again.
const bridgeOption = "com.docker.network.bridge.name"

// DefaultBridge is the session network's bridge interface in production.
const DefaultBridge = "atelier0"

// ErrNetworkNotIsolated: the session network exists but lets containers reach each
// other. Atelier refuses to start sessions on it rather than change it.
var ErrNetworkNotIsolated = errors.New("session network does not isolate containers")

// Backend talks to one Docker daemon.
type Backend struct {
	client  *http.Client
	network string
	bridge  string
}

var _ backend.Backend = (*Backend)(nil)

// New returns a Backend that dials the daemon at socketPath and puts every session on the
// bridge network named network (DefaultNetwork in production), creating it on first use
// with the Linux bridge named bridge (DefaultBridge in production). An empty bridge lets
// Docker name it, which only tests do: the host firewall can't name such a bridge.
func New(socketPath, network, bridge string) *Backend {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	return &Backend{client: &http.Client{Transport: tr}, network: network, bridge: bridge}
}

// createBody is the subset of POST /containers/create that Atelier sets. Fields left out
// get Docker's defaults; the ones that matter for isolation are set explicitly.
type createBody struct {
	Image      string            `json:"Image"`
	Entrypoint []string          `json:"Entrypoint,omitempty"`
	Cmd        []string          `json:"Cmd,omitempty"`
	Env        []string          `json:"Env,omitempty"`
	User       string            `json:"User"`
	WorkingDir string            `json:"WorkingDir"`
	Labels     map[string]string `json:"Labels,omitempty"`
	// Healthcheck is always {"Test": ["NONE"]}: the image's own check is turned off.
	// Atelier checks the IDE itself (the definition's Health), and an image's check runs
	// a process inside the session every few seconds: Jupyter's docker-stacks images run
	// a Python script every 3 s, 0.047 cores per idle session against 0.00002 without
	// it, which alone sits at the idle rule's 0.05-core bar (docs/design/idle.md).
	Healthcheck healthcheck `json:"Healthcheck"`
	HostConfig  hostConfig  `json:"HostConfig"`
}

type healthcheck struct {
	Test []string `json:"Test"`
}

type hostConfig struct {
	// Mounts, not Binds: structured, so no path can smuggle in mount options, and a
	// missing source is an error instead of a folder silently created as root.
	Mounts      []mount  `json:"Mounts"`
	Privileged  bool     `json:"Privileged"`
	CapDrop     []string `json:"CapDrop"`
	SecurityOpt []string `json:"SecurityOpt"`
	// PublishAllPorts false and no PortBindings: the session port is reachable only on
	// the container network, never on a host interface.
	PublishAllPorts bool `json:"PublishAllPorts"`
	// NetworkMode is always the isolated session network, never the default bridge
	// (where containers reach each other) or "host".
	NetworkMode string `json:"NetworkMode"`
	// Init runs Docker's init (tini) as PID 1, with the IDE under it. An IDE server as
	// PID 1 gets no default signal handling, so rserver ignores SIGTERM and every Stop
	// waits out its timeout and ends in SIGKILL (atelier-10f7686-N1); and it reaps only
	// its own children, so processes orphaned under it (a terminal's or R's system()
	// children) stay zombies for the session's life. tini forwards signals and reaps.
	Init bool `json:"Init"`
	// The profile's limits (ADR-0013), sent only when set. MemorySwap equal to Memory:
	// no swap beyond the limit, so a session that runs out is stopped by the kernel
	// rather than slowing the host by swapping.
	NanoCPUs   int64 `json:"NanoCPUs,omitempty"`
	Memory     int64 `json:"Memory,omitempty"`
	MemorySwap int64 `json:"MemorySwap,omitempty"`
}

type mount struct {
	Type        string      `json:"Type"`
	Source      string      `json:"Source"`
	Target      string      `json:"Target"`
	ReadOnly    bool        `json:"ReadOnly"`
	BindOptions bindOptions `json:"BindOptions"`
}

type bindOptions struct {
	// rprivate: mounts made later under the home on the host don't propagate in, and
	// nothing mounted inside the container propagates out.
	Propagation string `json:"Propagation"`
}

// Create implements backend.Backend.
func (b *Backend) Create(ctx context.Context, spec backend.Spec) (string, error) {
	if err := backend.Validate(spec); err != nil {
		return "", err
	}
	if err := checkHome(spec); err != nil {
		return "", err
	}
	// The Engine API never pulls on create (only the CLI does), but check explicitly so
	// the error says what is wrong and so a future API change cannot pull behind our back.
	// The image reference goes into the path unescaped, as the Docker CLI sends it: the
	// daemon matches /images/{name:.*}/json, and an escaped "/" is not found.
	if err := b.do(ctx, http.MethodGet, "/images/"+spec.Image+"/json", nil, "", nil); err != nil {
		if errors.Is(err, backend.ErrNotFound) {
			return "", fmt.Errorf("create container: %s: %w", spec.Image, backend.ErrImageNotPresent)
		}
		return "", fmt.Errorf("create container: inspect image %s: %w", spec.Image, err)
	}

	// Checked on every create, not cached: a network deleted and re-made without
	// isolation must not be used. It is one small local request.
	if err := b.ensureNetwork(ctx); err != nil {
		return "", fmt.Errorf("create container: %w", err)
	}

	body := createBody{
		Image:       spec.Image,
		Entrypoint:  spec.Entrypoint,
		Cmd:         spec.Cmd,
		Env:         spec.Env,
		User:        strconv.Itoa(spec.UID) + ":" + strconv.Itoa(spec.GID),
		WorkingDir:  spec.Home.Target,
		Labels:      spec.Labels,
		Healthcheck: healthcheck{Test: []string{"NONE"}},
		HostConfig: hostConfig{
			Mounts: []mount{{
				Type:        "bind",
				Source:      spec.Home.Source,
				Target:      spec.Home.Target,
				BindOptions: bindOptions{Propagation: "rprivate"},
			}},
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			NetworkMode: b.network,
			Init:        true,
			NanoCPUs:    int64(spec.CPUs) * 1e9,
			Memory:      spec.Memory,
			MemorySwap:  spec.Memory,
		},
	}
	q := ""
	if spec.Name != "" {
		q = "name=" + url.QueryEscape(spec.Name)
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := b.do(ctx, http.MethodPost, "/containers/create", body, q, &created); err != nil {
		return "", fmt.Errorf("create container from %s: %w", spec.Image, err)
	}
	if len(spec.Files) > 0 {
		if err := b.copyFiles(ctx, created.ID, spec.Files); err != nil {
			// Don't leave a half-built container behind.
			_ = b.Remove(context.WithoutCancel(ctx), created.ID)
			return "", err
		}
	}
	return created.ID, nil
}

type networkInfo struct {
	Driver  string            `json:"Driver"`
	Options map[string]string `json:"Options"`
}

// ensureNetwork makes sure the session network exists with inter-container traffic off,
// creating it if it is missing. An existing network that isn't an ICC-off bridge is
// refused, not modified: someone made it on purpose, and Docker can't change the option
// on a live network anyway.
func (b *Backend) ensureNetwork(ctx context.Context) error {
	path := "/networks/" + url.PathEscape(b.network)
	var info networkInfo
	err := b.do(ctx, http.MethodGet, path, nil, "", &info)
	if errors.Is(err, backend.ErrNotFound) {
		opts := map[string]string{iccOption: "false"}
		if b.bridge != "" {
			opts[bridgeOption] = b.bridge
		}
		body := map[string]any{
			"Name":    b.network,
			"Driver":  "bridge",
			"Options": opts,
			"Labels":  map[string]string{"atelier.network": "sessions"},
		}
		cerr := b.do(ctx, http.MethodPost, "/networks/create", body, "", nil)
		var ae *apiError
		if cerr != nil && !(errors.As(cerr, &ae) && ae.Status == http.StatusConflict) {
			return fmt.Errorf("create network %s: %w", b.network, cerr)
		}
		// Created now, or by a concurrent create (409): read back what is really there.
		err = b.do(ctx, http.MethodGet, path, nil, "", &info)
	}
	if err != nil {
		return fmt.Errorf("inspect network %s: %w", b.network, err)
	}
	if info.Driver != "bridge" || info.Options[iccOption] != "false" {
		return fmt.Errorf("%w: %s (driver %q, %s=%q)", ErrNetworkNotIsolated, b.network, info.Driver, iccOption, info.Options[iccOption])
	}
	if b.bridge != "" && info.Options[bridgeOption] != b.bridge {
		return fmt.Errorf("%w: %s has bridge %q, but the host firewall expects %q; remove the network (docker network rm %s) with no sessions running, and Atelier makes it again",
			ErrNetworkNotIsolated, b.network, info.Options[bridgeOption], b.bridge, b.network)
	}
	return nil
}

// RemoveNetwork deletes the session network. Docker refuses while containers are still
// attached. A network that is already gone is not an error. Used to clean up scratch
// networks in tests; production keeps its network.
func (b *Backend) RemoveNetwork(ctx context.Context) error {
	err := b.do(ctx, http.MethodDelete, "/networks/"+url.PathEscape(b.network), nil, "", nil)
	if err != nil && !errors.Is(err, backend.ErrNotFound) {
		return fmt.Errorf("remove network %s: %w", b.network, err)
	}
	return nil
}

// checkHome refuses a home that isn't a real directory owned by the session's account:
// a symlink, a file or socket, a folder owned by someone else (another user's home, /home
// itself, anything of root's such as /var/run). The launcher fills Home.Source from the
// OS account database, and this is the last point that sees the real host path.
//
// The last component is checked with Lstat; parents may be symlinks (/home -> /mnt/home
// is common). The owner can't swap the folder between this check and the mount, because
// that needs write access to its parent, and homes live in root-owned folders.
func checkHome(spec backend.Spec) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: home %s: %s", backend.ErrInvalidSpec, spec.Home.Source, fmt.Sprintf(format, a...))
	}
	fi, err := os.Lstat(spec.Home.Source)
	if err != nil {
		return bad("%v", err)
	}
	if !fi.IsDir() {
		return bad("not a directory (%s)", fi.Mode().Type())
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return bad("no owner information")
	}
	if int(st.Uid) != spec.UID {
		return bad("owned by UID %d, not the session's UID %d", st.Uid, spec.UID)
	}
	return nil
}

// copyFiles writes files into a created container with PUT /containers/{id}/archive.
func (b *Backend) copyFiles(ctx context.Context, id string, files []backend.File) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	// Sorted so the archive is the same for the same spec.
	sorted := append([]backend.File(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	for _, f := range sorted {
		hdr := &tar.Header{
			Name:     f.Path[1:], // relative to "/", the extraction root
			Mode:     f.Mode,
			Size:     int64(len(f.Content)),
			Typeflag: tar.TypeReg,
			ModTime:  time.Unix(0, 0),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return fmt.Errorf("copy files into %s: %w", short(id), err)
		}
		if _, err := tw.Write(f.Content); err != nil {
			return fmt.Errorf("copy files into %s: %w", short(id), err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("copy files into %s: %w", short(id), err)
	}
	path := "/containers/" + url.PathEscape(id) + "/archive"
	if err := b.do(ctx, http.MethodPut, path, &buf, "path=%2F", nil); err != nil {
		return fmt.Errorf("copy files into %s: %w", short(id), err)
	}
	return nil
}

// Start implements backend.Backend.
func (b *Backend) Start(ctx context.Context, id string) error {
	err := b.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, "", nil)
	if err != nil && !errors.Is(err, errNotModified) {
		return fmt.Errorf("start container %s: %w", short(id), err)
	}
	return nil
}

// Stop implements backend.Backend.
func (b *Backend) Stop(ctx context.Context, id string, timeout time.Duration) error {
	q := "t=" + strconv.Itoa(int(timeout.Round(time.Second)/time.Second))
	err := b.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop", nil, q, nil)
	if err != nil && !errors.Is(err, errNotModified) {
		return fmt.Errorf("stop container %s: %w", short(id), err)
	}
	return nil
}

// Exec implements backend.Backend. The process gets the container's user, environment,
// capabilities (none) and no-new-privileges, like the IDE itself. Its output is
// discarded; the exit code is polled for, so nothing has to read a hijacked stream.
func (b *Backend) Exec(ctx context.Context, id string, cmd []string) (int, error) {
	code, _, err := b.exec(ctx, id, cmd, false)
	return code, err
}

var _ backend.OutputExecer = (*Backend)(nil)

// ExecOutput implements backend.OutputExecer.
func (b *Backend) ExecOutput(ctx context.Context, id string, cmd []string) (int, []byte, error) {
	return b.exec(ctx, id, cmd, true)
}

// exec runs cmd and waits for its exit code; with capture, stdout is attached and
// returned (stderr is discarded).
func (b *Backend) exec(ctx context.Context, id string, cmd []string, capture bool) (int, []byte, error) {
	if len(cmd) == 0 {
		return 0, nil, errors.New("exec: empty command")
	}
	var created struct {
		ID string `json:"Id"`
	}
	body := map[string]any{"Cmd": cmd, "AttachStdout": capture, "AttachStderr": false}
	if err := b.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", body, "", &created); err != nil {
		return 0, nil, fmt.Errorf("exec in container %s: %w", short(id), err)
	}
	path := "/exec/" + url.PathEscape(created.ID)
	var out []byte
	if capture {
		// Not detached: the response is the command's output and ends when the
		// command does. Without a TTY it is always in Docker's stream framing, though
		// the daemon labels it application/vnd.docker.raw-stream when the connection
		// isn't upgraded (Docker 27), so the label isn't looked at.
		var raw rawBody
		if err := b.do(ctx, http.MethodPost, path+"/start", map[string]any{"Detach": false, "Tty": false}, "", &raw); err != nil {
			return 0, nil, fmt.Errorf("exec in container %s: start: %w", short(id), err)
		}
		out = demux(raw.buf.Bytes())
	} else if err := b.do(ctx, http.MethodPost, path+"/start", map[string]any{"Detach": true}, "", nil); err != nil {
		return 0, nil, fmt.Errorf("exec in container %s: start: %w", short(id), err)
	}
	for {
		var st struct {
			Running  bool `json:"Running"`
			ExitCode *int `json:"ExitCode"` // null until it has run
		}
		if err := b.do(ctx, http.MethodGet, path+"/json", nil, "", &st); err != nil {
			return 0, nil, fmt.Errorf("exec in container %s: inspect: %w", short(id), err)
		}
		if !st.Running && st.ExitCode != nil {
			return *st.ExitCode, out, nil
		}
		select {
		case <-ctx.Done():
			return 0, nil, fmt.Errorf("exec in container %s: %w", short(id), ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Remove implements backend.Backend. Anonymous volumes go with the container; the home
// bind mount is not a volume and is never touched.
func (b *Backend) Remove(ctx context.Context, id string) error {
	if err := b.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), nil, "force=1&v=1", nil); err != nil {
		return fmt.Errorf("remove container %s: %w", short(id), err)
	}
	return nil
}

var _ backend.CPUReader = (*Backend)(nil)

// CPUTime implements backend.CPUReader with one stats sample: one-shot, so Docker
// doesn't sample twice a second apart (atelier-0369a0a-N2).
func (b *Backend) CPUTime(ctx context.Context, id string) (time.Duration, error) {
	u, err := b.Usage(ctx, id)
	return u.CPU, err
}

var _ backend.UsageReader = (*Backend)(nil)

// Usage implements backend.UsageReader from the same one-shot stats sample. Memory is
// the working set as `docker stats` shows it: usage less the inactive file cache
// (cgroup v2 "inactive_file", v1 "total_inactive_file"), which the kernel reclaims
// before it would hit the limit.
func (b *Backend) Usage(ctx context.Context, id string) (backend.Usage, error) {
	var out struct {
		CPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"` // nanoseconds
			} `json:"cpu_usage"`
		} `json:"cpu_stats"`
		MemoryStats struct {
			Usage uint64            `json:"usage"`
			Stats map[string]uint64 `json:"stats"`
		} `json:"memory_stats"`
	}
	if err := b.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/stats", nil, "stream=false&one-shot=true", &out); err != nil {
		return backend.Usage{}, fmt.Errorf("read usage of container %s: %w", short(id), err)
	}
	mem := out.MemoryStats.Usage
	inactive, ok := out.MemoryStats.Stats["inactive_file"]
	if !ok {
		inactive = out.MemoryStats.Stats["total_inactive_file"]
	}
	if inactive < mem {
		mem -= inactive
	}
	return backend.Usage{CPU: time.Duration(out.CPUStats.CPUUsage.TotalUsage), Memory: int64(mem)}, nil
}

var _ backend.OutputReader = (*Backend)(nil)

// maxRawBody bounds a raw response read into memory (container output).
const maxRawBody = 1 << 20

// rawBody, as do's out, takes the response body as it is, up to maxRawBody.
type rawBody struct {
	buf         bytes.Buffer
	multiplexed bool // Docker's stream framing (no TTY): 8-byte headers before each chunk
}

// Output implements backend.OutputReader: the last lines of stdout and stderr from
// the container's log. Docker copies the two streams separately, so a line on one can
// land a little out of order with the other.
func (b *Backend) Output(ctx context.Context, id string, lines int) ([]byte, error) {
	var raw rawBody
	q := "stdout=1&stderr=1&tail=" + strconv.Itoa(lines)
	if err := b.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", nil, q, &raw); err != nil {
		return nil, fmt.Errorf("read output of container %s: %w", short(id), err)
	}
	if !raw.multiplexed {
		return raw.buf.Bytes(), nil
	}
	return demux(raw.buf.Bytes()), nil
}

// demux joins the payloads of Docker's multiplexed stream: each chunk is a header
// (stream, three zero bytes, a 4-byte big-endian length) and that many bytes. A
// truncated last chunk keeps what arrived.
func demux(b []byte) []byte {
	var out []byte
	for len(b) >= 8 {
		n := int(binary.BigEndian.Uint32(b[4:8]))
		b = b[8:]
		if n > len(b) {
			n = len(b)
		}
		out = append(out, b[:n]...)
		b = b[n:]
	}
	return out
}

// Inspect implements backend.Backend.
func (b *Backend) Inspect(ctx context.Context, id string) (backend.State, error) {
	var out struct {
		Image string `json:"Image"`
		State struct {
			Running  bool `json:"Running"`
			ExitCode int  `json:"ExitCode"`
		} `json:"State"`
		NetworkSettings struct {
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := b.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, "", &out); err != nil {
		return backend.State{}, fmt.Errorf("inspect container %s: %w", short(id), err)
	}
	st := backend.State{Running: out.State.Running, ExitCode: out.State.ExitCode, Image: out.Image}
	// A session container is attached to exactly one network; take its address. Sorted
	// so the choice is stable if that ever changes.
	names := make([]string, 0, len(out.NetworkSettings.Networks))
	for n := range out.NetworkSettings.Networks {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if ip := out.NetworkSettings.Networks[n].IPAddress; ip != "" {
			st.IP = ip
			break
		}
	}
	return st, nil
}

// List implements backend.Backend.
func (b *Backend) List(ctx context.Context, label string) ([]backend.Container, error) {
	if label == "" {
		return nil, errors.New("list containers: empty label")
	}
	filters, err := json.Marshal(map[string][]string{"label": {label}})
	if err != nil {
		return nil, err
	}
	var out []struct {
		ID     string            `json:"Id"`
		Labels map[string]string `json:"Labels"`
		State  string            `json:"State"`
	}
	if err := b.do(ctx, http.MethodGet, "/containers/json", nil, "all=1&filters="+url.QueryEscape(string(filters)), &out); err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	cs := make([]backend.Container, 0, len(out))
	for _, c := range out {
		// The daemon filters, but a container without the label must never be taken
		// for a session, so check again.
		if _, ok := c.Labels[label]; !ok {
			continue
		}
		cs = append(cs, backend.Container{ID: c.ID, Labels: c.Labels, Running: c.State == "running"})
	}
	return cs, nil
}

// errNotModified is Docker's 304: start of a running or stop of a stopped container.
var errNotModified = errors.New("not modified")

// apiError is a non-2xx answer from the daemon.
type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return fmt.Sprintf("docker: %d: %s", e.Status, e.Message) }

// do sends one request. body is JSON-encoded unless it is an io.Reader (sent as a tar).
// out, when non-nil, receives the decoded JSON response.
func (b *Backend) do(ctx context.Context, method, path string, body any, query string, out any) error {
	u := "http://docker/" + APIVersion + path
	if query != "" {
		u += "?" + query
	}
	var rd io.Reader
	ctype := ""
	switch v := body.(type) {
	case nil:
	case io.Reader:
		rd, ctype = v, "application/x-tar"
	default:
		js, err := json.Marshal(v)
		if err != nil {
			return err
		}
		rd, ctype = bytes.NewReader(js), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return errNotModified
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if raw, ok := out.(*rawBody); ok {
			raw.multiplexed = resp.Header.Get("Content-Type") == "application/vnd.docker.multiplexed-stream"
			_, err := io.Copy(&raw.buf, io.LimitReader(resp.Body, maxRawBody))
			return err
		}
		if out == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			return nil
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
	e := readAPIError(resp)
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w (%v)", backend.ErrNotFound, e)
	}
	return e
}

// readAPIError is the daemon's error for a response that isn't 2xx.
func readAPIError(resp *http.Response) *apiError {
	var msg struct {
		Message string `json:"message"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(raw, &msg) != nil || msg.Message == "" {
		msg.Message = string(raw)
	}
	return &apiError{Status: resp.StatusCode, Message: msg.Message}
}

var _ backend.Images = (*Backend)(nil)

// InspectImage returns the host's image for ref. The reference goes into the path
// unescaped, as in Create.
func (b *Backend) InspectImage(ctx context.Context, ref string) (backend.Image, error) {
	if !backend.ValidImage(ref) {
		return backend.Image{}, fmt.Errorf("inspect image: %w: image reference %q", backend.ErrInvalidSpec, ref)
	}
	var out struct {
		ID          string   `json:"Id"`
		RepoDigests []string `json:"RepoDigests"`
		Size        int64    `json:"Size"`
		Created     string   `json:"Created"`
	}
	if err := b.do(ctx, http.MethodGet, "/images/"+ref+"/json", nil, "", &out); err != nil {
		if errors.Is(err, backend.ErrNotFound) {
			return backend.Image{}, fmt.Errorf("inspect image %s: %w", ref, backend.ErrImageNotPresent)
		}
		return backend.Image{}, fmt.Errorf("inspect image %s: %w", ref, err)
	}
	img := backend.Image{ID: out.ID, Size: max(out.Size, 0)}
	if t, err := time.Parse(time.RFC3339Nano, out.Created); err == nil && t.Year() > 1970 {
		img.Created = t
	}
	for _, d := range out.RepoDigests {
		if _, digest, ok := strings.Cut(d, "@"); ok {
			img.Digest = digest
			break
		}
	}
	return img, nil
}

// pullParams splits ref the way the Docker CLI does for /images/create: the
// repository, and the tag or (preferred, when given) the digest.
func pullParams(ref string) (repo, tag string) {
	if at := strings.LastIndex(ref, "@"); at >= 0 {
		repo, tag = ref[:at], ref[at+1:]
		if c := strings.LastIndex(repo, ":"); c > strings.LastIndex(repo, "/") {
			repo = repo[:c]
		}
		return repo, tag
	}
	c := strings.LastIndex(ref, ":")
	return ref[:c], ref[c+1:]
}

// PullImage pulls ref. The daemon answers 200 at once and then streams progress as
// JSON objects; a failure partway arrives as an object with "error", so the whole
// stream is read. Registry credentials aren't sent: public registries, or ones the
// host reaches without them.
func (b *Backend) PullImage(ctx context.Context, ref string) error {
	if !backend.ValidImage(ref) || !backend.Pinned(ref) {
		return fmt.Errorf("pull image: %w: want a reference with a tag or digest, got %q", backend.ErrInvalidSpec, ref)
	}
	repo, tag := pullParams(ref)
	q := url.Values{"fromImage": {repo}, "tag": {tag}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker/"+APIVersion+"/images/create?"+q.Encode(), nil)
	if err != nil {
		return fmt.Errorf("pull image %s: %w", ref, err)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("pull image %s: %w", ref, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("pull image %s: %w", ref, readAPIError(resp))
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var m struct {
			Error string `json:"error"`
		}
		if err := dec.Decode(&m); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("pull image %s: reading progress: %w", ref, err)
		}
		if m.Error != "" {
			return fmt.Errorf("pull image %s: %s", ref, m.Error)
		}
	}
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
