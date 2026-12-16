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

	got, err := stow.Collect(t.Context(), home, []string{".config/sample", ".other"})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]bundle.Files{
		".config/sample": {"settings": []byte("edited"), "conf.d/linux": []byte("linux"), "extra": []byte("work")},
		".other":         {"settings": []byte("other")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collected %q, want %q", got, want)
	}
}

func TestCollectReportsConflicts(t *testing.T) {
	t.Parallel()

	home := testHome(t)
	write(t, home, "scripts/config/common/.config/sample/settings", "common")
	write(t, home, "scripts/config/linux/.config/sample/settings", "linux")

	_, err := stow.Collect(t.Context(), home, []string{".config/sample"})
	if err == nil || !strings.Contains(err.Error(), ".config/sample/settings") {
		t.Fatalf("expected Stow to identify the conflicting file, got %v", err)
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
		exec.CommandContext(t.Context(), "git", "add", "-f", "config"),
	} {
		cmd.Dir = repo

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", cmd, err, out)
		}
	}
}
