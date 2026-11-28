package config

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
)

// Image is one entry of the image catalogue (ADR-0014, D4): an image administrators
// publish for users to start sessions from. Atelier pulls it when it is published, that
// is when Atelier starts with it in the file (ADR-0004), and offers it in the New
// Session dialog once it is on the host.
type Image struct {
	// Name is the stable identifier the dialog and admin pages use, e.g. "r-4-5".
	Name string `json:"name" config:"required"`
	// Title is what users see, e.g. "R 4.5 + Python 3.12".
	Title string `json:"title" config:"required"`
	// Description is one line shown under the title. Optional.
	Description string `json:"description,omitempty"`
	// Reference is the image to pull, with a tag or digest, e.g.
	// "registry.example/atelier/r-py:2026.10".
	Reference string `json:"reference" config:"required"`
	// IDEs are the IDEs the image provides, e.g. [rstudio, code-server].
	IDEs []string `json:"ides" config:"required"`
}

var imageNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// line: text on one line with no space at either end, at most max characters.
func line(s string, max int) bool {
	return s == strings.TrimSpace(s) && utf8.RuneCountInString(s) <= max && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validateImages(images []Image, bad func(key, format string, args ...any)) {
	names, refs := map[string]bool{}, map[string]bool{}
	for i, im := range images {
		key := fmt.Sprintf("images[%d]", i)
		if !imageNameRE.MatchString(im.Name) {
			bad(key+".name", "want lowercase letters, digits and -, at most 32, got %q", im.Name)
		} else if names[im.Name] {
			bad(key+".name", "%q is used twice", im.Name)
		}
		names[im.Name] = true
		if im.Title == "" || !line(im.Title, 60) {
			bad(key+".title", "want a short name on one line, at most 60 characters, got %q", im.Title)
		}
		if !line(im.Description, 200) {
			bad(key+".description", "want one line, at most 200 characters, got %q", im.Description)
		}
		switch {
		case !backend.ValidImage(im.Reference):
			bad(key+".reference", "want an image reference like registry.example/atelier/r-py:2026.10, got %q", im.Reference)
		case !backend.Pinned(im.Reference):
			bad(key+".reference", "%q names no tag or digest; add one, such as :2026.10, so Atelier pulls that image and not every tag", im.Reference)
		case refs[im.Reference]:
			bad(key+".reference", "%q is published twice; give it one entry listing all its IDEs", im.Reference)
		}
		refs[im.Reference] = true
		if len(im.IDEs) == 0 {
			bad(key+".ides", "list the IDEs the image provides, from: %s", strings.Join(ide.Names(), ", "))
		}
		seen := map[string]bool{}
		for j, n := range im.IDEs {
			k := fmt.Sprintf("%s.ides[%d]", key, j)
			if _, err := ide.Lookup(n); err != nil {
				bad(k, "unknown IDE %q; want one of: %s", n, strings.Join(ide.Names(), ", "))
			} else if seen[n] {
				bad(k, "%q is listed twice", n)
			}
			seen[n] = true
		}
	}
}

// DefaultImages is the catalogue when the file has no images: one entry per IDE, with
// the image its definition was tested against, so a file written before the catalogue
// existed still lets users start every IDE.
func DefaultImages() []Image {
	var out []Image
	for _, n := range ide.Names() {
		d, err := ide.Lookup(n)
		if err != nil || d.Image == "" {
			continue
		}
		out = append(out, Image{Name: d.Name, Title: d.Title, Description: "Built-in image " + d.Image, Reference: d.Image, IDEs: []string{d.Name}})
	}
	return out
}

// IDEsWithoutImage lists the IDEs no entry of images provides: users can't start them.
func IDEsWithoutImage(images []Image) []string {
	have := map[string]bool{}
	for _, im := range images {
		for _, n := range im.IDEs {
			have[n] = true
		}
	}
	var out []string
	for _, n := range ide.Names() {
		if !have[n] {
			out = append(out, n)
		}
	}
	return out
}
