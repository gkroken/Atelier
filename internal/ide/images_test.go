package ide

import (
	"os"
	"path/filepath"
	"regexp"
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
