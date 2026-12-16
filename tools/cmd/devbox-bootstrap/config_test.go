package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/ddeville/scripts/tools/internal/devtools/config"
	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
)

func TestConfigRepair(t *testing.T) {
	t.Parallel()

	const extra = "extras/theme"

	spec := config.Spec{Name: "sample", Links: []string{"."}}
	files := bundle.Files{"settings": {}, extra: {Data: []byte("theme")}}

	i := installer{home: t.TempDir()}
	if _, err := i.runConfig(t.Context(), spec, files, options{}); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(i.home, ".config", spec.Name)
	if err := os.Remove(filepath.Join(dir, extra)); err != nil {
		t.Fatal(err)
	}

	if _, err := i.runConfig(t.Context(), spec, nil, options{check: true}); !errors.Is(err, errCheck) {
		t.Fatalf("check should detect damage without source files, got %v", err)
	}

	if _, err := i.runConfig(t.Context(), spec, files, options{}); err != nil {
		t.Fatal(err)
	}

	data, err := fs.ReadFile(os.DirFS(dir), extra)
	if err != nil || string(data) != "theme" {
		t.Fatalf("restored file = %q, %v", data, err)
	}
}
