package stow_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
	"github.com/ddeville/scripts/tools/internal/devtools/config/stow"
)

func TestCollect(t *testing.T) {
	t.Parallel()

	home := testHome(t)
	write(t, home, ".config/sample/settings", "local")
	write(t, home, "scripts/config/common/.config/sample/settings", "common")
	write(t, home, "scripts/config/common/.config/sample/ignored", "private")
	write(t, home, "scripts/config/common/.stow-local-ignore", "^/\\.config/sample/ignored$\n")
	write(t, home, "scripts/config/linux/.config/sample/conf.d/linux", "linux")
	write(t, home, "scripts/config/linux/.other/settings", "other")
	write(t, home, "scripts/config/linux/.config/unselected/settings", "unused")
	write(t, home, "scripts-openai/config/.config/sample/extra", "work")

	if err := os.Symlink("../../scripts-openai/config", filepath.Join(home, "scripts/config/openai")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("../../../../../.config/sample/settings", filepath.Join(home, "scripts/config/common/.config/sample/link")); err != nil {
		t.Fatal(err)
	}

	track(t, filepath.Join(home, "scripts"))
	track(t, filepath.Join(home, "scripts-openai"))

	write(t, home, "scripts/config/common/.config/sample/settings", "edited")
	write(t, home, "scripts-openai/config/.config/sample/state", "untracked")
	// Tracking this path in common must not authorize the overlay's untracked copy.
	write(t, home, "scripts-openai/config/.config/sample/ignored", "untracked")

	sample := stow.Source{Tree: "config", Root: ".config/sample"}
	other := stow.Source{Tree: "config", Root: ".other"}

	got, err := stow.Collect(t.Context(), home, []stow.Source{sample, other})
	if err != nil {
		t.Fatal(err)
	}

	want := map[stow.Source]bundle.Files{
		sample: {"settings": {Data: []byte("edited")}, "conf.d/linux": {Data: []byte("linux")}, "extra": {Data: []byte("work")}},
		other:  {"settings": {Data: []byte("other")}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collected %v, want %v", got, want)
	}
}

func TestCollectReportsConflicts(t *testing.T) {
	t.Parallel()

	home := testHome(t)
	write(t, home, "scripts/config/common/.config/sample/settings", "common")
	write(t, home, "scripts/config/linux/.config/sample/settings", "linux")

	_, err := stow.Collect(t.Context(), home, []stow.Source{{Tree: "config", Root: ".config/sample"}})
	if err == nil || !strings.Contains(err.Error(), ".config/sample/settings") {
		t.Fatalf("expected Stow to identify the conflicting file, got %v", err)
	}
}

func TestCollectSeparateTrees(t *testing.T) {
	t.Parallel()

	home := testHome(t)
	write(t, home, "scripts/config/linux/.local/share/desktop", "desktop")
	write(t, home, "scripts/config/common/.other", "unused")
	write(t, home, "scripts/bin/common/.local/bin/helper", "script")
	write(t, home, "scripts/bin/linux/.local/bin/linux", "linux")
	write(t, home, "scripts-openai/bin/.local/lib/library", "work")

	if err := os.Chmod(filepath.Join(home, "scripts/bin/common/.local/bin/helper"), 0o700); err != nil { // #nosec G302 -- Executable test fixture.
		t.Fatal(err)
	}

	if err := os.Symlink("../../scripts-openai/bin", filepath.Join(home, "scripts/bin/openai")); err != nil {
		t.Fatal(err)
	}

	track(t, filepath.Join(home, "scripts"))
	track(t, filepath.Join(home, "scripts-openai"))

	config := stow.Source{Tree: "config", Root: ".local"}
	scripts := stow.Source{Tree: "bin", Root: ".local"}

	got, err := stow.Collect(t.Context(), home, []stow.Source{config, scripts})
	if err != nil {
		t.Fatal(err)
	}

	want := map[stow.Source]bundle.Files{
		config: {"share/desktop": {Data: []byte("desktop")}},
		scripts: {
			"bin/helper":  {Data: []byte("script"), Executable: true},
			"bin/linux":   {Data: []byte("linux")},
			"lib/library": {Data: []byte("work")},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collected %v, want %v", got, want)
	}
}

func testHome(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("stow"); err != nil {
		t.Skip("requires GNU Stow")
	}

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

func track(t *testing.T, repo string) {
	t.Helper()

	for _, cmd := range []*exec.Cmd{
		exec.CommandContext(t.Context(), "git", "init", "-q"),
		exec.CommandContext(t.Context(), "git", "add", "-f", "."),
	} {
		cmd.Dir = repo

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", cmd, err, out)
		}
	}
}
