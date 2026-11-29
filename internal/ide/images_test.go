package ide

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Each built-in IDE has a site image in images/<name>/Dockerfile (scripts/build-images.sh)
// whose BASE is the definition's Image: an upgrade of one without the other would build
// site images from an image the definition's start script was never tried against.
func TestSiteImagesMatchDefinitions(t *testing.T) {
	base := regexp.MustCompile(`(?m)^ARG BASE=(\S+)$`)
	for _, name := range Names() {
		def, _ := Lookup(name)
		data, err := os.ReadFile(filepath.Join("..", "..", "images", name, "Dockerfile"))
		if err != nil {
			t.Errorf("%s: no site image: %v", name, err)
			continue
		}
		got := ""
		if m := base.FindSubmatch(data); m != nil {
			got = string(m[1])
		}
		if got != def.Image {
			t.Errorf("%s: images/%s/Dockerfile ARG BASE = %q, want the definition's %q", name, name, got, def.Image)
		}
	}
}

// The VS Code site image is built on the RStudio site image's base (ARG R_BASE), so
// both IDEs run the same R on the same OS and a package a user installs into their
// home from one loads in the other. If the RStudio definition moves to another image,
// the VS Code image must move with it.
func TestVSCodeImageSharesRStudioBase(t *testing.T) {
	rs, err := Lookup("rstudio")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "images", "code-server", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	if m := regexp.MustCompile(`(?m)^ARG R_BASE=(\S+)$`).FindSubmatch(data); m != nil {
		got = string(m[1])
	}
	if got != rs.Image {
		t.Errorf("images/code-server/Dockerfile ARG R_BASE = %q, want the RStudio definition's %q", got, rs.Image)
	}
	if !regexp.MustCompile(`(?m)^FROM \$\{R_BASE\}$`).Match(data) {
		t.Error("images/code-server/Dockerfile: the final stage must be FROM ${R_BASE}")
	}
}

// The RStudio and VS Code images share their R environment: the block between the
// "shared R environment" markers is the same, line for line, in both Dockerfiles, so
// both get the same layers, system libraries and site library.
func TestSharedREnvironmentIdentical(t *testing.T) {
	block := func(name string) string {
		data, err := os.ReadFile(filepath.Join("..", "..", "images", name, "Dockerfile"))
		if err != nil {
			t.Fatal(err)
		}
		s := string(data)
		i := strings.Index(s, "# ---- shared R environment")
		j := strings.Index(s, "# ---- end of the shared R environment ----")
		if i < 0 || j < i {
			t.Fatalf("images/%s/Dockerfile: no shared R environment block", name)
		}
		return s[i:j]
	}
	if rs, vs := block("rstudio"), block("code-server"); rs != vs {
		t.Errorf("the shared R environment differs between images/rstudio and images/code-server:\n--- rstudio\n%s\n--- code-server\n%s", rs, vs)
	}
}
