package docker

import (
	"archive/tar"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
)

// fakeDaemon is a Docker Engine API stand-in on a unix socket. It records every request
// and answers from handlers keyed by "METHOD /path" (API version stripped).
type fakeDaemon struct {
	mu       sync.Mutex
	calls    []string
	bodies   map[string][]byte
	handlers map[string]func(w http.ResponseWriter, body []byte)
}

func newFake(t *testing.T) (*fakeDaemon, *Backend) {
	t.Helper()
	// Short dir: unix socket paths are limited to ~108 bytes and t.TempDir can be long.
	dir, err := os.MkdirTemp("", "atd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDaemon{bodies: map[string][]byte{}, handlers: map[string]func(http.ResponseWriter, []byte){}}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/"+APIVersion)
		if r.URL.RawQuery != "" {
			key += "?" + r.URL.RawQuery
		}
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, key)
		f.bodies[key] = body
		h := f.handlers[key]
		f.mu.Unlock()
		if h == nil {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"no such thing"}`)
			return
		}
		h(w, body)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return f, New(sock, "atelier-test-net", "atltest0")
}

// isolatedNet answers the network lookup with an ICC-off bridge.
const isolatedNet = `{"Driver":"bridge","Options":{"com.docker.network.bridge.enable_icc":"false","com.docker.network.bridge.name":"atltest0"}}`

func (f *fakeDaemon) on(key string, status int, resp string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[key] = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, resp)
	}
}

func (f *fakeDaemon) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// spec returns a valid Spec whose home is a fresh folder owned by the test's own account,
// so the host-side home check passes.
func spec(t *testing.T) backend.Spec {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("run as a non-root user: a root-owned home is refused")
	}
	return backend.Spec{
		Name:       "atelier-test",
		Image:      "rocker/rstudio:4.5",
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"rserver"},
		Env:        []string{"USER=alice"},
		UID:        os.Getuid(),
		GID:        os.Getgid(),
		Home:       backend.Mount{Source: t.TempDir(), Target: "/home/alice"},
		Files: []backend.File{
			{Path: "/etc/passwd", Mode: 0o644, Content: []byte("alice:x:4321:4322::/home/alice:/bin/sh\n")},
			{Path: "/etc/group", Mode: 0o644, Content: []byte("alice:x:4322:\n")},
		},
		Labels: map[string]string{"atelier.session": "s1"},
	}
}

func TestCreateSendsOnlyTheHomeMountAndNoPrivileges(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /images/rocker/rstudio:4.5/json", 200, `{"Id":"sha256:img"}`)
	f.on("GET /networks/atelier-test-net", 200, isolatedNet)
	f.on("POST /containers/create?name=atelier-test", 201, `{"Id":"c0ffee"}`)
	f.on("PUT /containers/c0ffee/archive?path=%2F", 200, ``)

	sp := spec(t)
	id, err := b.Create(context.Background(), sp)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if id != "c0ffee" {
		t.Fatalf("id = %q", id)
	}

	// Decode generically so a field we don't model (Binds, PortBindings, Privileged...)
	// still shows up if it is ever sent.
	var got map[string]any
	if err := json.Unmarshal(f.bodies["POST /containers/create?name=atelier-test"], &got); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%d:%d", sp.UID, sp.GID); got["User"] != want {
		t.Errorf("User = %v, want %s", got["User"], want)
	}
	if got["WorkingDir"] != "/home/alice" {
		t.Errorf("WorkingDir = %v", got["WorkingDir"])
	}
	// Exact key sets, not a denylist: any field added to the request (Binds, Tmpfs,
	// GroupAdd, PortBindings, Runtime, ...) fails here until this test is updated on purpose.
	assertKeys(t, "body", got, "Image", "Entrypoint", "Cmd", "Env", "User", "WorkingDir", "Labels", "Healthcheck", "HostConfig")
	if hcheck, _ := got["Healthcheck"].(map[string]any); fmt.Sprint(hcheck["Test"]) != "[NONE]" {
		t.Errorf("Healthcheck = %v, want Test [NONE] (the image's own check off)", got["Healthcheck"])
	}
	hc := got["HostConfig"].(map[string]any)
	assertKeys(t, "HostConfig", hc, "Mounts", "Privileged", "CapDrop", "SecurityOpt", "PublishAllPorts", "NetworkMode", "Init")
	if hc["Init"] != true {
		t.Errorf("Init = %v, want true (an init as PID 1 forwards signals and reaps)", hc["Init"])
	}
	if hc["NetworkMode"] != "atelier-test-net" {
		t.Errorf("NetworkMode = %v, want the session network", hc["NetworkMode"])
	}
	if hc["Privileged"] != false || hc["PublishAllPorts"] != false {
		t.Errorf("Privileged=%v PublishAllPorts=%v", hc["Privileged"], hc["PublishAllPorts"])
	}
	if caps, _ := hc["CapDrop"].([]any); len(caps) != 1 || caps[0] != "ALL" {
		t.Errorf("CapDrop = %v, want [ALL]", hc["CapDrop"])
	}
	if so, _ := hc["SecurityOpt"].([]any); len(so) != 1 || so[0] != "no-new-privileges" {
		t.Errorf("SecurityOpt = %v", hc["SecurityOpt"])
	}
	mounts, _ := hc["Mounts"].([]any)
	if len(mounts) != 1 {
		t.Fatalf("Mounts = %v, want exactly the home", hc["Mounts"])
	}
	m := mounts[0].(map[string]any)
	assertKeys(t, "mount", m, "Type", "Source", "Target", "ReadOnly", "BindOptions")
	if m["Type"] != "bind" || m["Source"] != sp.Home.Source || m["Target"] != "/home/alice" || m["ReadOnly"] != false {
		t.Errorf("mount = %v", m)
	}
	bo := m["BindOptions"].(map[string]any)
	assertKeys(t, "BindOptions", bo, "Propagation")
	if bo["Propagation"] != "rprivate" {
		t.Errorf("Propagation = %v, want rprivate", bo["Propagation"])
	}

	// The files went in as a tar of root-owned regular files at the given paths.
	tr := tar.NewReader(strings.NewReader(string(f.bodies["PUT /containers/c0ffee/archive?path=%2F"])))
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Uid != 0 || h.Gid != 0 || h.Typeflag != tar.TypeReg || h.Mode != 0o644 {
			t.Errorf("%s: uid=%d gid=%d type=%c mode=%o", h.Name, h.Uid, h.Gid, h.Typeflag, h.Mode)
		}
		names = append(names, h.Name)
	}
	if strings.Join(names, ",") != "etc/group,etc/passwd" {
		t.Errorf("tar entries = %v", names)
	}
}

func assertKeys(t *testing.T, what string, m map[string]any, want ...string) {
	t.Helper()
	got := make([]string, 0, len(m))
	for k := range m {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s keys = %v, want exactly %v", what, got, want)
	}
}

// The home must be a real directory owned by the session's UID. Each case is refused
// before Docker is called.
// A profile's limits are sent as CPU and memory limits with no swap beyond; with no
// profile, none of the three keys is sent (the exact-keys test above).
func TestCreateSendsTheLimits(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /images/rocker/rstudio:4.5/json", 200, `{"Id":"sha256:img"}`)
	f.on("GET /networks/atelier-test-net", 200, isolatedNet)
	f.on("POST /containers/create?name=atelier-test", 201, `{"Id":"c0ffee"}`)
	f.on("PUT /containers/c0ffee/archive?path=%2F", 200, ``)
	sp := spec(t)
	sp.CPUs, sp.Memory = 4, 16<<30
	if _, err := b.Create(context.Background(), sp); err != nil {
		t.Fatal(err)
	}
	var got struct{ HostConfig map[string]any }
	if err := json.Unmarshal(f.bodies["POST /containers/create?name=atelier-test"], &got); err != nil {
		t.Fatal(err)
	}
	hc := got.HostConfig
	if hc["NanoCPUs"] != float64(4e9) || hc["Memory"] != float64(16<<30) || hc["MemorySwap"] != float64(16<<30) {
		t.Errorf("limits NanoCPUs=%v Memory=%v MemorySwap=%v", hc["NanoCPUs"], hc["Memory"], hc["MemorySwap"])
	}
}

func TestCreateRefusesHomeNotOwnedByTheUser(t *testing.T) {
	base := spec(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*backend.Spec){
		"root-owned folder":  func(s *backend.Spec) { s.Home.Source = "/etc" },
		"docker socket dir":  func(s *backend.Spec) { s.Home.Source = "/var/run" },
		"another uid":        func(s *backend.Spec) { s.UID++ },
		"symlink to own dir": func(s *backend.Spec) { s.Home.Source = link },
		"regular file":       func(s *backend.Spec) { s.Home.Source = file },
		"missing":            func(s *backend.Spec) { s.Home.Source = filepath.Join(dir, "nope") },
		"docker socket":      func(s *backend.Spec) { s.Home.Source = DefaultSocket },
		"/home itself":       func(s *backend.Spec) { s.Home.Source = "/home" },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			f, b := newFake(t)
			s := base
			mod(&s)
			_, err := b.Create(context.Background(), s)
			if !errors.Is(err, backend.ErrInvalidSpec) {
				t.Fatalf("err = %v, want ErrInvalidSpec", err)
			}
			if calls := f.callList(); len(calls) != 0 {
				t.Errorf("Docker was called: %v", calls)
			}
		})
	}
}

func TestCreateRefusesMissingImageWithoutPulling(t *testing.T) {
	f, b := newFake(t) // no handlers: the image lookup 404s
	_, err := b.Create(context.Background(), spec(t))
	if !errors.Is(err, backend.ErrImageNotPresent) {
		t.Fatalf("err = %v, want ErrImageNotPresent", err)
	}
	for _, c := range f.callList() {
		if strings.Contains(c, "/images/create") || strings.Contains(c, "/containers/create") {
			t.Errorf("unexpected call %s", c)
		}
	}
}

func TestCreateRefusesInvalidSpecBeforeTouchingDocker(t *testing.T) {
	f, b := newFake(t)
	s := spec(t)
	s.UID = 0
	_, err := b.Create(context.Background(), s)
	if !errors.Is(err, backend.ErrInvalidSpec) {
		t.Fatalf("err = %v, want ErrInvalidSpec", err)
	}
	if calls := f.callList(); len(calls) != 0 {
		t.Errorf("Docker was called: %v", calls)
	}
}

func TestCreateRemovesContainerWhenCopyFails(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /images/rocker/rstudio:4.5/json", 200, `{}`)
	f.on("GET /networks/atelier-test-net", 200, isolatedNet)
	f.on("POST /containers/create?name=atelier-test", 201, `{"Id":"c0ffee"}`)
	f.on("PUT /containers/c0ffee/archive?path=%2F", 500, `{"message":"disk full"}`)
	f.on("DELETE /containers/c0ffee?force=1&v=1", 204, ``)
	if _, err := b.Create(context.Background(), spec(t)); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v, want the copy error", err)
	}
	calls := f.callList()
	if calls[len(calls)-1] != "DELETE /containers/c0ffee?force=1&v=1" {
		t.Errorf("last call = %s, want the remove", calls[len(calls)-1])
	}
}

func TestCreateMakesTheSessionNetworkWithICCOff(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /images/rocker/rstudio:4.5/json", 200, `{}`)
	created := false
	f.mu.Lock()
	f.handlers["GET /networks/atelier-test-net"] = func(w http.ResponseWriter, _ []byte) {
		if !created {
			w.WriteHeader(404)
			io.WriteString(w, `{"message":"network atelier-test-net not found"}`)
			return
		}
		io.WriteString(w, isolatedNet)
	}
	f.handlers["POST /networks/create"] = func(w http.ResponseWriter, _ []byte) {
		created = true
		w.WriteHeader(201)
		io.WriteString(w, `{"Id":"n1"}`)
	}
	f.mu.Unlock()
	f.on("POST /containers/create?name=atelier-test", 201, `{"Id":"c0ffee"}`)
	f.on("PUT /containers/c0ffee/archive?path=%2F", 200, ``)

	if _, err := b.Create(context.Background(), spec(t)); err != nil {
		t.Fatalf("Create: %v", err)
	}
	var body struct {
		Name    string
		Driver  string
		Options map[string]string
	}
	if err := json.Unmarshal(f.bodies["POST /networks/create"], &body); err != nil {
		t.Fatal(err)
	}
	if body.Name != "atelier-test-net" || body.Driver != "bridge" || body.Options[iccOption] != "false" || body.Options[bridgeOption] != "atltest0" {
		t.Errorf("network create = %+v", body)
	}
}

// A network that already exists but lets containers talk to each other is refused, and
// no container is created on it.
func TestCreateRefusesANetworkThatIsNotIsolated(t *testing.T) {
	for name, resp := range map[string]string{
		"icc on":      `{"Driver":"bridge","Options":{"com.docker.network.bridge.enable_icc":"true"}}`,
		"icc default": `{"Driver":"bridge","Options":{}}`,
		"not bridge":  `{"Driver":"overlay","Options":{"com.docker.network.bridge.enable_icc":"false"}}`,
		// Isolated, but not on the bridge the host firewall names.
		"docker's bridge name": `{"Driver":"bridge","Options":{"com.docker.network.bridge.enable_icc":"false"}}`,
		"another bridge":       `{"Driver":"bridge","Options":{"com.docker.network.bridge.enable_icc":"false","com.docker.network.bridge.name":"docker0"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f, b := newFake(t)
			f.on("GET /images/rocker/rstudio:4.5/json", 200, `{}`)
			f.on("GET /networks/atelier-test-net", 200, resp)
			_, err := b.Create(context.Background(), spec(t))
			if !errors.Is(err, ErrNetworkNotIsolated) {
				t.Fatalf("err = %v, want ErrNetworkNotIsolated", err)
			}
			for _, c := range f.callList() {
				if strings.HasPrefix(c, "POST /containers/create") || strings.HasPrefix(c, "POST /networks/create") {
					t.Errorf("unexpected call %s", c)
				}
			}
		})
	}
}

func TestStartStopTolerateNotModified(t *testing.T) {
	f, b := newFake(t)
	f.on("POST /containers/c1/start", 304, ``)
	f.on("POST /containers/c1/stop?t=5", 304, ``)
	if err := b.Start(context.Background(), "c1"); err != nil {
		t.Errorf("Start: %v", err)
	}
	if err := b.Stop(context.Background(), "c1", 5*time.Second); err != nil {
		t.Errorf("Stop: %v", err)
	}
}

func TestNotFoundIsErrNotFound(t *testing.T) {
	_, b := newFake(t)
	if _, err := b.Inspect(context.Background(), "nope"); !errors.Is(err, backend.ErrNotFound) {
		t.Errorf("Inspect: %v", err)
	}
	if err := b.Remove(context.Background(), "nope"); !errors.Is(err, backend.ErrNotFound) {
		t.Errorf("Remove: %v", err)
	}
}

func TestInspect(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /containers/c1/json", 200, `{"Image":"sha256:abc","State":{"Running":true,"ExitCode":0},
		"NetworkSettings":{"Networks":{"bridge":{"IPAddress":"172.17.0.5"}}}}`)
	st, err := b.Inspect(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Running || st.IP != "172.17.0.5" || st.Image != "sha256:abc" {
		t.Errorf("state = %+v", st)
	}
}

func TestList(t *testing.T) {
	f, b := newFake(t)
	f.on(`GET /containers/json?all=1&filters=%7B%22label%22%3A%5B%22atelier.session%22%5D%7D`, 200, `[
		{"Id":"c1","Labels":{"atelier.session":"s1","atelier.owner":"alice"},"State":"running"},
		{"Id":"c2","Labels":{"atelier.session":"s2"},"State":"exited"},
		{"Id":"c3","Labels":{"other":"x"},"State":"running"}]`)
	cs, err := b.List(context.Background(), "atelier.session")
	if err != nil {
		t.Fatal(err)
	}
	// c3 lacks the label: a daemon that ignored the filter must not hand it back.
	want := []backend.Container{
		{ID: "c1", Labels: map[string]string{"atelier.session": "s1", "atelier.owner": "alice"}, Running: true},
		{ID: "c2", Labels: map[string]string{"atelier.session": "s2"}, Running: false},
	}
	if !reflect.DeepEqual(cs, want) {
		t.Errorf("List = %+v\nwant %+v", cs, want)
	}
	if _, err := b.List(context.Background(), ""); err == nil {
		t.Error("List with an empty label: no error (it would list every container)")
	}
}

func TestErrorMessageFromDaemon(t *testing.T) {
	f, b := newFake(t)
	f.on("POST /containers/c1/start", 500, `{"message":"cannot start: boom"}`)
	err := b.Start(context.Background(), "c1")
	var ae *apiError
	if !errors.As(err, &ae) || ae.Status != 500 || ae.Message != "cannot start: boom" {
		t.Errorf("err = %v", err)
	}
}

// Exec creates an exec as the container's own user (no User field), starts it
// detached, and polls until it has run, returning its exit code.
func TestExec(t *testing.T) {
	f, b := newFake(t)
	f.on("POST /containers/c0ffee/exec", 201, `{"Id":"e1"}`)
	f.on("POST /exec/e1/start", 200, ``)
	polls := 0
	f.mu.Lock()
	f.handlers["GET /exec/e1/json"] = func(w http.ResponseWriter, _ []byte) {
		polls++
		switch polls {
		case 1: // created, not yet run
			io.WriteString(w, `{"Running":false,"ExitCode":null}`)
		case 2:
			io.WriteString(w, `{"Running":true,"ExitCode":null}`)
		default:
			io.WriteString(w, `{"Running":false,"ExitCode":3}`)
		}
	}
	f.mu.Unlock()
	code, err := b.Exec(context.Background(), "c0ffee", []string{"/bin/sh", "-c", "exit 3"})
	if err != nil || code != 3 || polls != 3 {
		t.Fatalf("Exec = %d, %v after %d polls", code, err, polls)
	}
	var body map[string]any
	if err := json.Unmarshal(f.bodies["POST /containers/c0ffee/exec"], &body); err != nil {
		t.Fatal(err)
	}
	assertKeys(t, "exec", body, "Cmd", "AttachStdout", "AttachStderr")
	if !strings.Contains(string(f.bodies["POST /exec/e1/start"]), `"Detach":true`) {
		t.Errorf("start body %s", f.bodies["POST /exec/e1/start"])
	}
	// A container that is gone, or a context that ends, is an error, not exit code 0.
	if _, err := b.Exec(context.Background(), "gone", []string{"true"}); err == nil {
		t.Error("exec in a missing container succeeded")
	}
	f.mu.Lock()
	f.handlers["GET /exec/e1/json"] = func(w http.ResponseWriter, _ []byte) { io.WriteString(w, `{"Running":true,"ExitCode":null}`) }
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := b.Exec(ctx, "c0ffee", []string{"sleep", "9"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("exec past its context: %v", err)
	}
	if _, err := b.Exec(context.Background(), "c0ffee", nil); err == nil {
		t.Error("an empty command was run")
	}
}

func TestInspectImage(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /images/rocker/rstudio:4.5/json", 200, `{"Id":"sha256:img","RepoDigests":["rocker/rstudio@sha256:dig"],"Size":2134567890,"Created":"2026-11-02T09:15:04.123456789Z"}`)
	f.on("GET /images/old/r:1/json", 200, `{"Id":"sha256:old","Created":"0001-01-01T00:00:00Z"}`)
	img, err := b.InspectImage(context.Background(), "rocker/rstudio:4.5")
	if want := time.Date(2026, 11, 2, 9, 15, 4, 123456789, time.UTC); err != nil || img.ID != "sha256:img" || img.Digest != "sha256:dig" || img.Size != 2134567890 || !img.Created.Equal(want) {
		t.Fatalf("InspectImage = %+v, %v", img, err)
	}
	// Docker reports a zero time for an image without a build date: none.
	if img, err := b.InspectImage(context.Background(), "old/r:1"); err != nil || !img.Created.IsZero() || img.Size != 0 {
		t.Errorf("image without size or date = %+v, %v", img, err)
	}
	if _, err := b.InspectImage(context.Background(), "rocker/other:1"); !errors.Is(err, backend.ErrImageNotPresent) {
		t.Errorf("absent image: err = %v, want ErrImageNotPresent", err)
	}
	if _, err := b.InspectImage(context.Background(), "x/../y:1"); !errors.Is(err, backend.ErrInvalidSpec) {
		t.Errorf("bad reference: err = %v, want ErrInvalidSpec", err)
	}
}

func TestPullImage(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	for _, c := range []struct {
		name, ref, key string
		status         int
		resp, wantErr  string
	}{
		{"tag", "rocker/rstudio:4.5", "POST /images/create?fromImage=rocker%2Frstudio&tag=4.5", 200,
			`{"status":"Pulling from rocker/rstudio"}` + "\n" + `{"status":"Download complete"}`, ""},
		{"registry with port", "reg.example:5000/a/r:1", "POST /images/create?fromImage=reg.example%3A5000%2Fa%2Fr&tag=1", 200, `{"status":"ok"}`, ""},
		{"digest wins over tag", "rocker/rstudio:4.5@" + digest, "POST /images/create?fromImage=rocker%2Frstudio&tag=sha256%3A" + strings.Repeat("b", 64), 200, `{"status":"ok"}`, ""},
		{"error midway", "rocker/rstudio:4.5", "POST /images/create?fromImage=rocker%2Frstudio&tag=4.5", 200,
			`{"status":"Pulling"}` + "\n" + `{"error":"unexpected EOF","errorDetail":{"message":"unexpected EOF"}}`, "unexpected EOF"},
		{"refused at once", "rocker/nope:1", "POST /images/create?fromImage=rocker%2Fnope&tag=1", 404, `{"message":"manifest unknown"}`, "manifest unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, b := newFake(t)
			f.on(c.key, c.status, c.resp)
			err := b.PullImage(context.Background(), c.ref)
			if c.wantErr == "" && err != nil {
				t.Fatalf("PullImage: %v (calls %v)", err, f.callList())
			}
			if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("PullImage err = %v, want %q", err, c.wantErr)
			}
		})
	}
}

func TestPullImageRefusesUnpinnedBeforeTouchingDocker(t *testing.T) {
	f, b := newFake(t)
	for _, ref := range []string{"rocker/rstudio", "reg.example:5000/a/r", "x/../y:1"} {
		if err := b.PullImage(context.Background(), ref); !errors.Is(err, backend.ErrInvalidSpec) {
			t.Errorf("PullImage(%q) err = %v, want ErrInvalidSpec", ref, err)
		}
	}
	if calls := f.callList(); len(calls) != 0 {
		t.Errorf("calls = %v, want none", calls)
	}
}

// CPUTime asks for one stats sample (one-shot, not streamed) and returns the
// cumulative CPU time; an error from the daemon is an error, never zero CPU.
func TestCPUTime(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /containers/c1/stats?stream=false&one-shot=true", 200, `{"cpu_stats":{"cpu_usage":{"total_usage":1500000000}}}`)
	got, err := b.CPUTime(context.Background(), "c1")
	if err != nil || got != 1500*time.Millisecond {
		t.Fatalf("CPUTime = %v, %v; calls %v", got, err, f.callList())
	}
	if _, err := b.CPUTime(context.Background(), "gone"); err == nil {
		t.Error("a missing container read as zero CPU")
	}
}

// Memory is the working set: usage less the inactive file cache, cgroup v2 or v1.
func TestUsage(t *testing.T) {
	f, b := newFake(t)
	f.on("GET /containers/v2/stats?stream=false&one-shot=true", 200,
		`{"cpu_stats":{"cpu_usage":{"total_usage":2000000000}},"memory_stats":{"usage":1000,"stats":{"inactive_file":300}}}`)
	f.on("GET /containers/v1/stats?stream=false&one-shot=true", 200,
		`{"cpu_stats":{"cpu_usage":{"total_usage":1}},"memory_stats":{"usage":1000,"stats":{"total_inactive_file":100}}}`)
	f.on("GET /containers/odd/stats?stream=false&one-shot=true", 200,
		`{"memory_stats":{"usage":100,"stats":{"inactive_file":500}}}`)
	for id, want := range map[string]backend.Usage{"v2": {CPU: 2 * time.Second, Memory: 700}, "v1": {CPU: 1, Memory: 900}, "odd": {Memory: 100}} {
		got, err := b.Usage(context.Background(), id)
		if err != nil || got != want {
			t.Errorf("%s: Usage = %+v, %v; want %+v", id, got, err, want)
		}
	}
	if _, err := b.Usage(context.Background(), "gone"); err == nil {
		t.Error("a missing container read as zero use")
	}
}

// Output asks for the last lines of both streams and takes apart Docker's framing
// when there's no TTY; a TTY container's log comes as it is.
func TestOutput(t *testing.T) {
	f, b := newFake(t)
	frame := func(stream byte, s string) []byte {
		h := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
		return append(h, s...)
	}
	mux := append(append(frame(1, "listening on 8787\n"), frame(2, "warning: x\n")...), frame(1, "trunc")[:10]...)
	f.handlers["GET /containers/c1/logs?stdout=1&stderr=1&tail=50"] = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		w.Write(mux)
	}
	f.handlers["GET /containers/tty/logs?stdout=1&stderr=1&tail=50"] = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Type", "application/octet-stream")
		io.WriteString(w, "plain\n")
	}
	got, err := b.Output(context.Background(), "c1", 50)
	if err != nil || string(got) != "listening on 8787\nwarning: x\ntr" {
		t.Errorf("Output = %q, %v", got, err)
	}
	if got, err := b.Output(context.Background(), "tty", 50); err != nil || string(got) != "plain\n" {
		t.Errorf("tty Output = %q, %v", got, err)
	}
	if _, err := b.Output(context.Background(), "gone", 50); err == nil {
		t.Error("a missing container gave output")
	}
	if !strings.Contains(strings.Join(f.callList(), " "), "GET /containers/c1/logs") {
		t.Errorf("calls %v", f.callList())
	}
}

// ExecOutput attaches stdout (not stderr), starts undetached, takes Docker's framing
// apart, and returns the exit code with the output.
func TestExecOutput(t *testing.T) {
	f, b := newFake(t)
	f.on("POST /containers/c0ffee/exec", 201, `{"Id":"e2"}`)
	f.mu.Lock()
	f.handlers["POST /exec/e2/start"] = func(w http.ResponseWriter, _ []byte) {
		// Framed, but labelled raw, as Docker 27 does without a connection upgrade.
		w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
		w.Write(append([]byte{1, 0, 0, 0, 0, 0, 0, 11}, "1795946499\n"...))
	}
	f.handlers["GET /exec/e2/json"] = func(w http.ResponseWriter, _ []byte) {
		io.WriteString(w, `{"Running":false,"ExitCode":0}`)
	}
	f.mu.Unlock()
	code, out, err := b.ExecOutput(context.Background(), "c0ffee", []string{"cat", "/tmp/x"})
	if err != nil || code != 0 || string(out) != "1795946499\n" {
		t.Fatalf("ExecOutput = %d, %q, %v", code, out, err)
	}
	var body map[string]any
	if err := json.Unmarshal(f.bodies["POST /containers/c0ffee/exec"], &body); err != nil {
		t.Fatal(err)
	}
	if body["AttachStdout"] != true || body["AttachStderr"] != false {
		t.Errorf("exec body %v", body)
	}
	if !strings.Contains(string(f.bodies["POST /exec/e2/start"]), `"Detach":false`) {
		t.Errorf("start body %s", f.bodies["POST /exec/e2/start"])
	}
	if _, _, err := b.ExecOutput(context.Background(), "gone", []string{"true"}); err == nil {
		t.Error("a missing container gave output")
	}
}
