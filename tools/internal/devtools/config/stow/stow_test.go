//nolint:paralleltest // The fixtures isolate Git through process environment variables.
package stow_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
	"github.com/ddeville/scripts/tools/internal/devtools/config/stow"
	"github.com/ddeville/scripts/tools/internal/git/testgit"
)

func TestCollectTrackedStowFiles(t *testing.T) {
	home := testHome(t)
	write(t, home, ".config/sample/settings", "local")
	write(t, home, "scripts/config/common/.config/sample/settings", "common")
	write(t, home, "scripts/config/common/.config/sample/ignored", "private")
	write(t, home, "scripts/config/common/.stow-local-ignore", "^/\\.config/sample/ignored$\n")
	write(t, home, "scripts/config/linux/.config/sample/conf.d/linux", "linux")
	write(t, home, "scripts/config/linux/.local/share/desktop", "desktop")
	write(t, home, "scripts-openai/config/.config/sample/extra", "work")
	write(t, home, "scripts/bin/common/.local/bin/helper", "script")
	write(t, home, "scripts/bin/linux/.local/bin/linux", "linux")
	write(t, home, "scripts-openai/bin/.local/lib/library", "work")

	if err := os.Chmod(filepath.Join(home, "scripts/bin/common/.local/bin/helper"), 0o700); err != nil { // #nosec G302 -- Executable test fixture.
		t.Fatal(err)
	}

	for _, tree := range []string{"bin", "config"} {
		if err := os.Symlink("../../scripts-openai/"+tree, filepath.Join(home, "scripts", tree, "openai")); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Symlink("../../../../../.config/sample/settings", filepath.Join(home, "scripts/config/common/.config/sample/link")); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{"scripts", "scripts-openai"} {
		repo := filepath.Join(home, dir)
		testgit.Run(t, repo, "init", "-q", "--template=")
		testgit.Run(t, repo, "add", "-f", ".")
	}

	write(t, home, "scripts/config/common/.config/sample/settings", "edited")
	write(t, home, "scripts-openai/config/.config/sample/state", "untracked")
	// Tracking this path in common must not authorize the overlay's untracked copy.
	write(t, home, "scripts-openai/config/.config/sample/ignored", "untracked")

	sample := stow.Source{Tree: "config", Root: ".config/sample"}
	desktop := stow.Source{Tree: "config", Root: ".local"}
	scripts := stow.Source{Tree: "bin", Root: ".local"}

	got, err := stow.Collect(t.Context(), home, []stow.Source{sample, desktop, scripts})
	if err != nil {
		t.Fatal(err)
	}

	want := map[stow.Source]bundle.Files{
		sample: {
			"settings":     {Data: []byte("edited")},
			"conf.d/linux": {Data: []byte("linux")},
			"extra":        {Data: []byte("work")},
		},
		desktop: {"share/desktop": {Data: []byte("desktop")}},
		scripts: {
			"bin/helper":  {Data: []byte("script"), Executable: true},
			"bin/linux":   {Data: []byte("linux")},
			"lib/library": {Data: []byte("work")},
		},
	}

	for source, files := range got {
		for path, file := range files {
			expected, ok := want[source][path]
			if !ok {
				t.Errorf("unexpected file %s/%s/%s", source.Tree, source.Root, path)
			} else if !bytes.Equal(file.Data, expected.Data) || file.Executable != expected.Executable {
				t.Errorf("%s/%s/%s = %q (executable %t), want %q (executable %t)",
					source.Tree, source.Root, path, file.Data, file.Executable, expected.Data, expected.Executable)
			}
		}
	}

	for source, files := range want {
		for path := range files {
			if _, ok := got[source][path]; !ok {
				t.Errorf("missing file %s/%s/%s", source.Tree, source.Root, path)
			}
		}
	}
}

func TestCollectReportsConflicts(t *testing.T) {
	home := testHome(t)
	write(t, home, "scripts/config/common/.config/sample/settings", "common")
	write(t, home, "scripts/config/linux/.config/sample/settings", "linux")

	_, err := stow.Collect(t.Context(), home, []stow.Source{{Tree: "config", Root: ".config/sample"}})
	if err == nil || !strings.Contains(err.Error(), ".config/sample/settings") {
		t.Fatalf("expected Stow to identify the conflicting file, got %v", err)
	}
}

func testHome(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("stow"); err != nil {
		t.Skip("requires GNU Stow")
	}

	testgit.Isolate(t)

	return t.TempDir()
}

func write(t *testing.T, home, path, contents string) {
	t.Helper()

	name := filepath.Join(home, path)
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
