package config

import (
	"strings"
	"testing"
)

const withImages = minimal + `images:
  - name: r-4-5
    title: R 4.5 + Python 3.12
    description: Tidyverse, Quarto and pandas
    reference: registry.example:5000/atelier/r-py:2026.10
    ides: [rstudio, code-server]
  - name: jupyter
    title: JupyterLab
    reference: quay.io/jupyter/minimal-notebook:lab-4.6.5
    ides: [jupyterlab]
`

func TestImagesLoad(t *testing.T) {
	c, err := Load([]byte(withImages), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	images, builtIn := c.Catalogue()
	if builtIn || len(images) != 2 {
		t.Fatalf("Catalogue = %+v, %v", images, builtIn)
	}
	if im := images[0]; im.Name != "r-4-5" || im.Reference != "registry.example:5000/atelier/r-py:2026.10" || len(im.IDEs) != 2 || im.IDEs[1] != "code-server" || im.Description == "" {
		t.Errorf("first image %+v", im)
	}
	if left := IDEsWithoutImage(images); len(left) != 0 {
		t.Errorf("IDEsWithoutImage = %v", left)
	}
	if left := IDEsWithoutImage(images[1:]); strings.Join(left, ",") != "code-server,rstudio" {
		t.Errorf("IDEsWithoutImage(jupyter only) = %v", left)
	}
}

// A file without images gets one built-in image per IDE, so it keeps working.
func TestImagesDefault(t *testing.T) {
	c, err := Load([]byte(minimal), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	images, builtIn := c.Catalogue()
	if !builtIn || len(images) != 3 || len(IDEsWithoutImage(images)) != 0 {
		t.Fatalf("Catalogue = %+v, %v", images, builtIn)
	}
	for _, im := range images {
		if len(im.IDEs) != 1 || im.IDEs[0] != im.Name || im.Reference == "" {
			t.Errorf("default %+v", im)
		}
	}
	// The defaults pass the same checks as a file's entries.
	var errs []string
	validateImages(images, func(key, format string, args ...any) { errs = append(errs, key) })
	if len(errs) > 0 {
		t.Errorf("defaults refused: %v", errs)
	}
}

func TestImagesRefusals(t *testing.T) {
	for _, tc := range []struct{ name, from, to, want string }{
		{"no tag", "r-py:2026.10", "r-py", "images[0].reference: \"registry.example:5000/atelier/r-py\" names no tag or digest"},
		{"bad reference", "r-py:2026.10", "r-py:2026.10 ; rm", "images[0].reference: want an image reference"},
		{"path climb", "atelier/r-py", "../r-py", "images[0].reference: want an image reference"},
		{"same reference twice", "quay.io/jupyter/minimal-notebook:lab-4.6.5", "registry.example:5000/atelier/r-py:2026.10", "images[1].reference: \"registry.example:5000/atelier/r-py:2026.10\" is published twice"},
		{"unknown IDE", "ides: [jupyterlab]", "ides: [positron]", "images[1].ides[0]: unknown IDE \"positron\""},
		{"IDE twice", "ides: [jupyterlab]", "ides: [jupyterlab, jupyterlab]", "images[1].ides[1]: \"jupyterlab\" is listed twice"},
		{"no IDEs", "ides: [jupyterlab]", "ides: []", "images[1].ides: list the IDEs"},
		{"IDEs missing", "    ides: [jupyterlab]\n", "", "images[1].ides: required"},
		{"duplicate name", "name: jupyter", "name: r-4-5", "images[1].name: \"r-4-5\" is used twice"},
		{"bad name", "name: jupyter", "name: Jupyter Lab", "images[1].name: want lowercase"},
		{"no title", "    title: JupyterLab\n", "", "images[1].title: required"},
		{"title on two lines", "title: JupyterLab", "title: \"Jupyter\\nLab\"", "images[1].title: want a short name"},
		{"long description", "Tidyverse, Quarto and pandas", strings.Repeat("x", 201), "images[0].description: want one line"},
		{"unknown key", "    ides: [jupyterlab]\n", "    ides: [jupyterlab]\n    pull: always\n", "images[1].pull: unknown key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(withImages, tc.from) {
				t.Fatalf("test: %q not in the document", tc.from)
			}
			_, err := Load([]byte(strings.Replace(withImages, tc.from, tc.to, 1)), env(nil))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v\nwant it to contain %q", err, tc.want)
			}
		})
	}
}
