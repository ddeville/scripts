package main

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ddeville/scripts/tools/internal/devtools/config"
)

func TestConfigRepair(t *testing.T) {
	t.Parallel()

	const extra = "plugins/extra.lua"

	builds := 0
	spec := config.Spec{
		Name:     "editor",
		Required: []string{"init.lua"},
		Pack: func(_ context.Context, _ string, dst *tar.Writer) error {
			builds++

			for _, name := range []string{"init.lua", extra} {
				if err := dst.WriteHeader(&tar.Header{Name: name, Mode: 0o644}); err != nil {
					return fmt.Errorf("write %s: %w", name, err)
				}
			}

			return nil
		},
	}

	i := installer{home: t.TempDir()}
	if _, err := i.runConfig(t.Context(), spec, options{}); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(i.home, ".config", spec.Name, extra)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if _, err := i.runConfig(t.Context(), spec, options{check: true}); !errors.Is(err, errCheck) || builds != 1 {
		t.Fatalf("check should detect damage without rebuilding, got %v after %d builds", err, builds)
	}

	if _, err := i.runConfig(t.Context(), spec, options{}); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("install did not restore the missing file: %v", err)
	}
}
