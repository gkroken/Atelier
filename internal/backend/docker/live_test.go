package docker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
)

// TestLive runs a real container. It needs a Docker daemon and an image already on the
// host, so it runs only when asked:
//
//	ATELIER_DOCKER_LIVE=1 [ATELIER_LIVE_IMAGE=rocker/rstudio:4.5] scripts/test.sh -run TestLive ./internal/backend/docker/
//
// It runs the container as the test's own account ID, with a scratch home under a temp
// dir, and checks from the outside what the container saw.
func TestLive(t *testing.T) {
	image := liveImage(t)
	uid, gid := os.Getuid(), os.Getgid()
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	passwd := fmt.Sprintf("tester:x:%d:%d::/home/tester:/bin/sh\n", uid, gid)

	b := liveBackend(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	id, err := b.Create(ctx, backend.Spec{
		Image:      image,
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd: []string{`set -e
			id -u > out.uid; id -g > out.gid; id -un > out.name
			cp /etc/passwd out.passwd
			grep '^CapEff:' /proc/self/status > out.caps
			grep -c ' /home/tester ' /proc/self/mountinfo > out.homemounts
			cat /sys/fs/cgroup/memory.max > out.memmax; cat /sys/fs/cgroup/cpu.max > out.cpumax
			cat /sys/fs/cgroup/memory.swap.max > out.swapmax 2>/dev/null || echo none > out.swapmax`},
		CPUs:   1,
		Memory: 512 << 20,
		UID:    uid,
		GID:    gid,
		Home:   backend.Mount{Source: home, Target: "/home/tester"},
		Files:  []backend.File{{Path: "/etc/passwd", Mode: 0o644, Content: []byte(passwd)}},
		Labels: map[string]string{"atelier.test": "live"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		if err := b.Remove(context.Background(), id); err != nil {
			t.Errorf("Remove: %v", err)
		}
	})
	if err := b.Start(ctx, id); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var st backend.State
	for {
		if st, err = b.Inspect(ctx, id); err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if !st.Running {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("container still running after 60 s")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if st.ExitCode != 0 {
		t.Fatalf("container exited %d", st.ExitCode)
	}

	read := func(name string) string {
		t.Helper()
		p := filepath.Join(home, name)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		fi, _ := os.Stat(p)
		if sys := fi.Sys().(*syscall.Stat_t); int(sys.Uid) != uid || int(sys.Gid) != gid {
			t.Errorf("%s owned by %d:%d on the host, want %d:%d", name, sys.Uid, sys.Gid, uid, gid)
		}
		return strings.TrimSpace(string(data))
	}
	// The profile's limits reach the kernel (cgroup v2): 512 MiB, one CPU, no swap.
	if got := read("out.memmax"); got != "536870912" {
		t.Errorf("memory.max = %s, want 536870912", got)
	}
	if got := read("out.cpumax"); got != "100000 100000" {
		t.Errorf("cpu.max = %s, want one CPU (100000 100000)", got)
	}
	if got := read("out.swapmax"); got != "0" && got != "none" {
		t.Errorf("memory.swap.max = %s, want 0", got)
	}
	if got := read("out.uid"); got != fmt.Sprint(uid) {
		t.Errorf("uid in container = %s, want %d", got, uid)
	}
	if got := read("out.gid"); got != fmt.Sprint(gid) {
		t.Errorf("gid in container = %s, want %d", got, gid)
	}
	if got := read("out.name"); got != "tester" {
		t.Errorf("user name in container = %s, want tester (from the copied passwd)", got)
	}
	if got := read("out.passwd"); got+"\n" != passwd {
		t.Errorf("container /etc/passwd = %q, want only the owner's line", got)
	}
	if got := read("out.caps"); got != "CapEff:\t0000000000000000" {
		t.Errorf("effective capabilities = %q, want none", got)
	}
	if got := read("out.homemounts"); got != "1" {
		t.Errorf("home mounted %s times, want 1", got)
	}
}

const liveNet = "atelier-live-test-net"

// liveImage skips unless live tests were asked for, and returns the image to use.
func liveImage(t *testing.T) string {
	t.Helper()
	if os.Getenv("ATELIER_DOCKER_LIVE") != "1" {
		t.Skip("set ATELIER_DOCKER_LIVE=1 to run against the local Docker daemon")
	}
	if os.Getuid() == 0 {
		t.Skip("run as a non-root user: sessions never run as root")
	}
	if image := os.Getenv("ATELIER_LIVE_IMAGE"); image != "" {
		return image
	}
	return "rocker/rstudio:4.5"
}

// liveBackend returns a Backend on a scratch session network, removed after the test.
func liveBackend(t *testing.T) *Backend {
	t.Helper()
	b := New(DefaultSocket, liveNet, "")
	t.Cleanup(func() {
		// Best effort: another live test may still have containers on it.
		_ = b.do(context.Background(), "DELETE", "/networks/"+liveNet, nil, "", nil)
	})
	return b
}

// TestLiveSessionsCannotReachEachOther starts two sessions on the session network: B
// serves HTTP, A tries to connect to it. The host reaching B is the control that shows B
// was listening, so A's failure is the network refusing, not B being down.
func TestLiveSessionsCannotReachEachOther(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	run := func(name string, env []string, script string) (string, string) {
		t.Helper()
		home := t.TempDir()
		id, err := b.Create(ctx, backend.Spec{
			Image:      image,
			Entrypoint: []string{"/bin/bash", "-c"},
			Cmd:        []string{script},
			Env:        env,
			UID:        os.Getuid(),
			GID:        os.Getgid(),
			Home:       backend.Mount{Source: home, Target: "/home/" + name},
			Labels:     map[string]string{"atelier.test": "live"},
		})
		if err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
		t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
		if err := b.Start(ctx, id); err != nil {
			t.Fatalf("Start %s: %v", name, err)
		}
		return id, home
	}

	bid, _ := run("bob", nil, "exec python3 -m http.server 8787")
	st, err := b.Inspect(ctx, bid)
	if err != nil || st.IP == "" {
		t.Fatalf("Inspect bob: %+v %v", st, err)
	}
	target := net.JoinHostPort(st.IP, "8787")
	// Control: the host (where the proxy runs) reaches bob.
	var hostErr error
	for i := 0; i < 100; i++ {
		var c net.Conn
		if c, hostErr = net.DialTimeout("tcp", target, time.Second); hostErr == nil {
			c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if hostErr != nil {
		t.Fatalf("host can't reach bob at %s, so the test proves nothing: %v", target, hostErr)
	}

	aid, ahome := run("alice", []string{"TARGET_IP=" + st.IP},
		`if timeout 3 bash -c 'echo > /dev/tcp/$TARGET_IP/8787'; then echo reached; else echo blocked; fi > out`)
	for {
		ast, err := b.Inspect(ctx, aid)
		if err != nil {
			t.Fatalf("Inspect alice: %v", err)
		}
		if !ast.Running {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("alice still running")
		case <-time.After(100 * time.Millisecond):
		}
	}
	out, err := os.ReadFile(filepath.Join(ahome, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "blocked" {
		t.Errorf("alice's session connecting to bob's %s: %s, want blocked", target, got)
	}
}

// The session network's bridge has the name Atelier gives it, the one the host
// firewall names (deploy/firewall).
func TestLiveBridgeName(t *testing.T) {
	liveImage(t)
	bridge := fmt.Sprintf("atltest%04x", os.Getpid()&0xffff)
	b := New(DefaultSocket, "atelier-live-bridge-net", bridge)
	t.Cleanup(func() { _ = b.RemoveNetwork(context.Background()) })
	if err := b.ensureNetwork(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := net.InterfaceByName(bridge); err != nil {
		t.Errorf("no interface %s on the host: %v", bridge, err)
	}
	// The same network made again elsewhere with another name is refused.
	other := New(DefaultSocket, "atelier-live-bridge-net", bridge+"x")
	if err := other.ensureNetwork(context.Background()); !errors.Is(err, ErrNetworkNotIsolated) {
		t.Errorf("a network on another bridge: %v", err)
	}
}

// A session's processes run under an init: a stop signal reaches the IDE at once (no
// waiting out the stop timeout), and orphaned processes are reaped.
func TestLiveInitStopsPromptlyAndReaps(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	home := t.TempDir()
	spec := backend.Spec{
		Image: image, UID: os.Getuid(), GID: os.Getgid(),
		Home: backend.Mount{Source: home, Target: "/home/tester"},
		// sh as the "IDE": it leaves an orphan that exits after sh has become sleep (a
		// zombie unless something reaps it), and sleep doesn't handle SIGTERM, as
		// rserver doesn't.
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"(sleep 0.3 &) ; exec sleep 600"},
	}
	id, err := b.Create(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
	if err := b.Start(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	// docker top doesn't list zombies; the container's /proc does.
	out, err := exec.Command("docker", "exec", id, "sh", "-c", `grep -l '^State:[[:space:]]*Z' /proc/[0-9]*/status || true`).CombinedOutput()
	if err != nil {
		t.Fatalf("docker exec: %v %s", err, out)
	}
	if z := strings.TrimSpace(string(out)); z != "" {
		t.Errorf("zombies in the session: %s", z)
	}
	start := time.Now()
	if err := b.Stop(context.Background(), id, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Stop took %s: the stop signal didn't reach the process", d)
	}
}

// Exec runs as the session's account, with its environment, and reports the exit code;
// what it does in the home lands there owned by the account.
func TestLiveExec(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	home := t.TempDir()
	id, err := b.Create(context.Background(), backend.Spec{
		Image: image, UID: os.Getuid(), GID: os.Getgid(),
		Home:       backend.Mount{Source: home, Target: "/home/tester"},
		Env:        []string{"ATELIER_SESSION_ID=abc"},
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"exec sleep 600"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
	if err := b.Start(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	code, err := b.Exec(ctx, id, []string{"/bin/sh", "-c", `echo "$(id -u) $ATELIER_SESSION_ID" > /home/tester/out; exit 3`})
	if err != nil || code != 3 {
		t.Fatalf("Exec = %d, %v", code, err)
	}
	out, err := os.ReadFile(filepath.Join(home, "out"))
	if want := fmt.Sprintf("%d abc\n", os.Getuid()); err != nil || string(out) != want {
		t.Errorf("out = %q, %v; want %q", out, err, want)
	}
	if fi, err := os.Stat(filepath.Join(home, "out")); err == nil && fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		t.Errorf("out owned by %d", fi.Sys().(*syscall.Stat_t).Uid)
	}
}

// TestLiveExecOutput: stdout comes back (stderr doesn't), with the exit code, as the
// container's user.
func TestLiveExecOutput(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	id, err := b.Create(context.Background(), backend.Spec{
		Image: image, UID: os.Getuid(), GID: os.Getgid(),
		Home:       backend.Mount{Source: t.TempDir(), Target: "/home/tester"},
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"exec sleep 600"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
	if err := b.Start(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	code, out, err := b.ExecOutput(ctx, id, []string{"/bin/sh", "-c", `id -u; echo noise >&2; exit 4`})
	if want := fmt.Sprintf("%d\n", os.Getuid()); err != nil || code != 4 || string(out) != want {
		t.Errorf("ExecOutput = %d, %q, %v; want 4, %q", code, out, err, want)
	}
}

// List finds containers by label, running or stopped, and Inspect names the image ID.
func TestLiveListAndImage(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	label := "atelier.livetest." + strconv.Itoa(os.Getpid())
	mk := func(start bool) string {
		id, err := b.Create(context.Background(), backend.Spec{
			Image: image, UID: os.Getuid(), GID: os.Getgid(),
			Home:       backend.Mount{Source: t.TempDir(), Target: "/home/tester"},
			Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{"exec sleep 600"},
			Labels: map[string]string{label: "x"},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
		if start {
			if err := b.Start(context.Background(), id); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	running, stopped := mk(true), mk(false)
	cs, err := b.List(context.Background(), label)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range cs {
		got[c.ID] = c.Running
	}
	if len(got) != 2 || got[running] != true || got[stopped] != false {
		t.Errorf("List = %+v; want %s running and %s stopped", cs, running[:12], stopped[:12])
	}
	st, err := b.Inspect(context.Background(), running)
	if err != nil {
		t.Fatal(err)
	}
	var want struct{ ID string }
	if err := b.do(context.Background(), "GET", "/images/"+image+"/json", nil, "", &want); err != nil {
		t.Fatal(err)
	}
	if st.Image == "" || st.Image != want.ID {
		t.Errorf("Inspect image = %q, want %q", st.Image, want.ID)
	}
}

// TestLiveImages inspects the live image and pulls it again (already there: the
// registry says it is up to date), and pulls a tag that doesn't exist, to see the
// registry's real error come back. Needs the registry reachable.
func TestLiveImages(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	img, err := b.InspectImage(ctx, image)
	if err != nil || !strings.HasPrefix(img.ID, "sha256:") || img.Size <= 0 || img.Created.IsZero() {
		t.Fatalf("InspectImage(%s) = %+v, %v", image, img, err)
	}
	t.Logf("%s: id %s, digest %q, %d bytes, built %s", image, img.ID[:19], img.Digest, img.Size, img.Created)
	if _, err := b.InspectImage(ctx, "atelier.invalid/none:1"); !errors.Is(err, backend.ErrImageNotPresent) {
		t.Errorf("absent image: %v, want ErrImageNotPresent", err)
	}
	if err := b.PullImage(ctx, image); err != nil {
		t.Errorf("pull of a present image: %v", err)
	}
	err = b.PullImage(ctx, "rocker/rstudio:atelier-no-such-tag")
	if err == nil {
		t.Fatal("pull of a missing tag succeeded")
	}
	t.Logf("missing tag: %v", err)
}

// CPUTime reads a real container's cumulative CPU: a busy loop for about 2 s adds
// about 2 s of CPU (one core), and an idle container's counter barely moves.
func TestLiveCPUTime(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	id, err := b.Create(context.Background(), backend.Spec{
		Image: image, UID: os.Getuid(), GID: os.Getgid(),
		Home:       backend.Mount{Source: t.TempDir(), Target: "/home/tester"},
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"exec sleep 600"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
	if err := b.Start(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	before, err := b.CPUTime(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	idle, err := b.CPUTime(ctx, id)
	if err != nil || idle-before > 50*time.Millisecond {
		t.Fatalf("idle container used %v in 1 s (%v)", idle-before, err)
	}
	if code, err := b.Exec(ctx, id, []string{"/bin/sh", "-c", `end=$(($(date +%s)+2)); while [ $(date +%s) -lt $end ]; do :; done`}); err != nil || code != 0 {
		t.Fatalf("busy loop: %d %v", code, err)
	}
	busy, err := b.CPUTime(ctx, id)
	if used := busy - idle; err != nil || used < 900*time.Millisecond || used > 3500*time.Millisecond {
		t.Errorf("a ~2 s busy loop used %v of CPU (%v)", used, err)
	}
	// Memory: a process holding 64 MB shows up in the working set.
	before2, err := b.Usage(ctx, id)
	if err != nil || before2.Memory <= 0 || before2.CPU < busy {
		t.Fatalf("Usage = %+v, %v", before2, err)
	}
	go b.Exec(ctx, id, []string{"/bin/sh", "-c", `a=$(head -c 67108864 /dev/zero | tr '\0' x); sleep 5`})
	time.Sleep(3 * time.Second)
	held, err := b.Usage(ctx, id)
	if err != nil || held.Memory-before2.Memory < 48<<20 {
		t.Errorf("holding 64 MB: memory %d -> %d (%v)", before2.Memory, held.Memory, err)
	}
	t.Logf("memory idle %d MB, holding 64 MB %d MB", before2.Memory>>20, held.Memory>>20)
}

// TestLiveImageHealthcheckOff: an image with its own HEALTHCHECK (Jupyter's docker-stacks
// image runs a Python script every 3 s) runs none in a session container.
func TestLiveImageHealthcheckOff(t *testing.T) {
	liveImage(t)
	const image = "quay.io/jupyter/minimal-notebook:lab-4.6.5"
	b := liveBackend(t)
	ctx := context.Background()
	id, err := b.Create(ctx, backend.Spec{
		Image: image, UID: os.Getuid(), GID: os.Getgid(),
		Home:       backend.Mount{Source: t.TempDir(), Target: "/home/tester"},
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"exec sleep 600"},
	})
	if err != nil {
		t.Skipf("%s not on this host: %v", image, err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
	if err := b.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second) // past the image's 3 s start period and interval
	var got struct {
		Config struct {
			Healthcheck struct{ Test []string }
		}
		State struct{ Health *struct{ Status string } }
	}
	if err := b.do(ctx, "GET", "/containers/"+id+"/json", nil, "", &got); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got.Config.Healthcheck.Test) != "[NONE]" || got.State.Health != nil {
		t.Errorf("healthcheck %v, health %+v: want the image's check off", got.Config.Healthcheck.Test, got.State.Health)
	}
}

// TestLiveOutput: the last lines of stdout and stderr, Docker's framing removed.
func TestLiveOutput(t *testing.T) {
	image := liveImage(t)
	b := liveBackend(t)
	ctx := context.Background()
	id, err := b.Create(ctx, backend.Spec{
		Image: image, UID: os.Getuid(), GID: os.Getgid(),
		Home:       backend.Mount{Source: t.TempDir(), Target: "/home/tester"},
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{`for i in $(seq 1 80); do echo "line $i"; done; echo "to stderr" >&2; exec sleep 600`},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background(), id) })
	if err := b.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	// Docker copies stdout and stderr separately, so a line on one can land a little
	// out of order with the other: check what's there and the tail's length, not order.
	var out []byte
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if out, err = b.Output(ctx, id, 200); err == nil && strings.Contains(string(out), "to stderr") && strings.Contains(string(out), "line 80\n") {
			break
		}
	}
	if err != nil || strings.Count(string(out), "\n") != 81 || !strings.Contains(string(out), "to stderr\n") || !strings.Contains(string(out), "line 1\n") {
		t.Errorf("Output(200) = %q, %v; want all 80 lines and the stderr one", out, err)
	}
	if out, err := b.Output(ctx, id, 5); err != nil || strings.Count(string(out), "\n") != 5 {
		t.Errorf("Output(5) = %q, %v; want 5 lines", out, err)
	}
}
