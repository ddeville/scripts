package config_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/ddeville/scripts/tools/internal/devtools/config"
	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
)

func codexFixture(t *testing.T) (config.Spec, bundle.Files) {
	t.Helper()

	files := bundle.Files{
		"AGENTS.md":                        {Data: []byte("instructions")},
		"skills/personal/example/SKILL.md": {Data: []byte("personal")},
		"config.shared.toml": {Data: []byte(`approval_policy = "on-request"
[tui]
theme = "dark"
terminal_title = ["thread-id"]
`)},
	}

	return catalogSpec(t, "codex"), files
}

func TestCodexBundleExcludesLocalState(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec, files := codexFixture(t)

	clean, err := spec.Bundle(t.Context(), home, files, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	files["auth.json"] = bundle.File{Data: []byte("local")}
	files["config.toml"] = bundle.File{Data: []byte("local")}
	files["skills/personal-local/SKILL.md"] = bundle.File{Data: []byte("local")}

	got, err := spec.Bundle(t.Context(), home, files, io.Discard)
	if err != nil || got != clean {
		t.Fatalf("local files changed the outgoing bundle: got %+v, %v, want %+v", got, err, clean)
	}
}

func TestCodexSettings(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec, files := codexFixture(t)
	apply(t, home, spec, files)

	root := filepath.Join(home, ".codex")
	local := filepath.Join(root, "config.toml")

	if info, err := os.Lstat(local); err != nil || info.Mode() != 0o600 {
		t.Fatalf("expected private regular config file, got %v, %v", info, err)
	}

	const edits = `approval_policy = "never"
[tui]
theme = "light"
terminal_title = ["model"]
notifications = true
[projects."/repo"]
trust_level = "trusted"
`
	if err := os.WriteFile(local, []byte(edits), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, status, err := install.Inspect(t.Context(), home, spec); err != nil || status.Problem == "" {
		t.Fatalf("expected drift, got %+v, %v", status, err)
	}

	checkFile(t, root, "config.toml", edits)

	apply(t, home, spec, files)

	data, err := fs.ReadFile(os.DirFS(root), "config.toml")
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	if err := toml.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"approval_policy": "on-request",
		"tui":             map[string]any{"theme": "dark", "terminal_title": []any{"thread-id"}, "notifications": true},
		"projects":        map[string]any{"/repo": map[string]any{"trust_level": "trusted"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged config = %#v, want %#v", got, want)
	}
}

func TestCodexUpgradePreservesLocalState(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec, files := codexFixture(t)
	root := filepath.Join(home, ".codex")
	guide := filepath.Join(root, "AGENTS.md")
	work := filepath.Join(root, "skills/openai")

	const skill = "skills/openai/example/SKILL.md"

	files[skill] = bundle.File{Data: []byte("work")}
	apply(t, home, spec, files)
	checkFile(t, root, skill, "work")

	original, err := os.Lstat(guide)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, "auth.json"), []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Updating without the work overlay should withdraw only its managed link.
	delete(files, skill)
	files["AGENTS.md"] = bundle.File{Data: []byte("updated")}
	files["skills/personal/example/SKILL.md"] = bundle.File{Data: []byte("updated skill")}
	apply(t, home, spec, files)

	if _, err := os.Lstat(work); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("work skills link remains: %v", err)
	}

	if updated, err := os.Lstat(guide); err != nil || !os.SameFile(original, updated) {
		t.Fatalf("update replaced the public link: %v", err)
	}

	checkFile(t, root, "AGENTS.md", "updated")
	checkFile(t, root, "skills/personal/example/SKILL.md", "updated skill")
	checkFile(t, root, "auth.json", "local")

	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(work, "local"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	apply(t, home, spec, files)
	checkFile(t, work, "local", "keep")
}

func TestCodexInvalidSettings(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec, files := codexFixture(t)
	apply(t, home, spec, files)

	const invalid = "local_setting = 1\nlocal_setting = 2"
	if err := os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte(invalid), 0o600); err != nil {
		t.Fatal(err)
	}

	files["AGENTS.md"] = bundle.File{Data: []byte("replacement")}
	r, path := artifact(t, home, spec, files)

	target, err := install.Open(home, spec)
	if err != nil {
		t.Fatal(err)
	}

	err = target.Install(t.Context(), r, path)
	if err == nil || !strings.Contains(err.Error(), "invalid local TOML") || strings.Contains(err.Error(), "local_setting") {
		t.Fatalf("expected a parse error without config contents, got %v", err)
	}

	root := filepath.Join(home, ".codex")
	checkFile(t, root, "AGENTS.md", "instructions")
	checkFile(t, root, "config.toml", invalid)
}
