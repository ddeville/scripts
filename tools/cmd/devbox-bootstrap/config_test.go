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

func TestConfigRepairWithUnchangedBundle(t *testing.T) {
	t.Parallel()

	const extra = "extras/theme"

	spec := config.Spec{Name: "sample", Links: []string{"."}}
	files := bundle.Files{extra: {Data: []byte("theme")}}

	i := installer{home: t.TempDir()}
	dir := filepath.Join(i.home, ".config", spec.Name)

	if _, err := i.runConfig(t.Context(), spec, files, options{}); err != nil {
		t.Fatal(err)
	}

	// Either the nested file or the public symlink can disappear while the
	// source bundle and installed receipt stay the same.
	for _, path := range []string{filepath.Join(dir, extra), dir} {
		if _, err := i.runConfig(t.Context(), spec, nil, options{check: true}); err != nil {
			t.Fatalf("check healthy installation without source files: %v", err)
		}

		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}

		if _, err := i.runConfig(t.Context(), spec, nil, options{check: true}); !errors.Is(err, errCheck) {
			t.Fatalf("check after removing %s: %v, want failed check", path, err)
		}

		if _, err := i.runConfig(t.Context(), spec, files, options{}); err != nil {
			t.Fatalf("repair after removing %s: %v", path, err)
		}

		data, err := fs.ReadFile(os.DirFS(dir), extra)
		if err != nil || string(data) != "theme" {
			t.Fatalf("after removing %s, restored file = %q, %v", path, data, err)
		}
	}
}
