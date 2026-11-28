package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const example = "../../deploy/config/atelier.example.yaml"

// The worked example passes -config-check, given the secret its placeholder names.
func TestExamplePassesConfigCheck(t *testing.T) {
	t.Setenv("ATELIER_OIDC_CLIENT_SECRET", "s3cret")
	var out strings.Builder
	if err := checkConfig(example, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "config ok: "+example+"\n" {
		t.Errorf("output %q", out.String())
	}
}

func TestDevExamplePassesConfigCheck(t *testing.T) {
	var out strings.Builder
	if err := checkConfig("../../deploy/config/atelier.dev.yaml", &out); err != nil {
		t.Fatal(err)
	}
}

func TestConfigCheckRefuses(t *testing.T) {
	t.Setenv("ATELIER_OIDC_CLIENT_SECRET", "") // restored after the test
	os.Unsetenv("ATELIER_OIDC_CLIENT_SECRET")
	bad := filepath.Join(t.TempDir(), "atelier.yaml")
	os.WriteFile(bad, []byte("server: {listen: 127.0.0.1:1}\n"), 0o600)
	for _, tc := range []struct{ path, want string }{
		{"", "-config-check needs -config"},
		{example, "auth.oidc.clientSecret: environment variable ATELIER_OIDC_CLIENT_SECRET is not set"},
		{bad, "server.mainHost: required"},
		{filepath.Join(t.TempDir(), "missing.yaml"), "no such file"},
	} {
		var out strings.Builder
		err := checkConfig(tc.path, &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
			t.Errorf("%q: err %v, out %q; want an error containing %q", tc.path, err, out.String(), tc.want)
		}
	}
}

// -config-check says when the built-in images are used, and warns of an IDE no image
// provides: a file that would leave users unable to start it still loads.
func TestConfigCheckImageNotes(t *testing.T) {
	data, err := os.ReadFile("../../deploy/config/atelier.dev.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	noImages := filepath.Join(dir, "a.yaml")
	os.WriteFile(noImages, data, 0o600)
	oneImage := filepath.Join(dir, "b.yaml")
	os.WriteFile(oneImage, append(data, []byte("\nimages:\n  - {name: r, title: R, reference: rocker/rstudio:4.5, ides: [rstudio]}\n")...), 0o600)
	for path, want := range map[string]string{
		noImages: "note: no images listed; the built-in image for each IDE is used\n",
		oneImage: "warning: no image provides code-server; users can't start it\nwarning: no image provides jupyterlab; users can't start it\n",
	} {
		var out strings.Builder
		if err := checkConfig(path, &out); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimPrefix(out.String(), "config ok: "+path+"\n"); got != want {
			t.Errorf("%s: output %q, want %q", filepath.Base(path), got, want)
		}
	}
}
