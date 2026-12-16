package config_test

import (
	"errors"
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

	for _, spec := range config.Catalog() {
		if spec.Name == "codex" {
			return spec, files
		}
	}

	t.Fatal("missing codex configuration")

	return config.Spec{}, nil
}

func TestCodexSettings(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec, files := codexFixture(t)
	apply(t, home, spec, files)

	root := os.DirFS(filepath.Join(home, ".codex"))
	local := filepath.Join(home, ".codex/config.toml")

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

	if data, err := fs.ReadFile(root, "config.toml"); err != nil || string(data) != edits {
		t.Fatalf("inspection modified settings: %q, %v", data, err)
	}

	apply(t, home, spec, files)

	data, err := fs.ReadFile(root, "config.toml")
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

	if _, status, err := install.Inspect(t.Context(), home, spec); err != nil || status.Problem != "" {
		t.Fatalf("after repair: %+v, %v", status, err)
	}
}

func TestCodexWorkSkills(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec, files := codexFixture(t)
	work := filepath.Join(home, ".codex/skills/openai")

	const skill = "skills/openai/example/SKILL.md"

	files[skill] = bundle.File{Data: []byte("work")}
	apply(t, home, spec, files)

	if data, err := fs.ReadFile(os.DirFS(work), "example/SKILL.md"); err != nil || string(data) != "work" {
		t.Fatalf("work skill = %q, %v", data, err)
	}

	delete(files, skill)
	apply(t, home, spec, files)

	if _, err := os.Lstat(work); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected the managed link to be removed: %v", err)
	}

	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}

	apply(t, home, spec, files)

	if info, err := os.Lstat(work); err != nil || !info.IsDir() {
		t.Fatalf("unmanaged skills directory changed: %v, %v", info, err)
	}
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

	if err := target.Install(t.Context(), r, path); err == nil || strings.Contains(err.Error(), "local_setting") {
		t.Fatalf("expected a parse error without config contents, got %v", err)
	}

	root := os.DirFS(filepath.Join(home, ".codex"))
	for name, want := range map[string]string{"AGENTS.md": "instructions", "config.toml": invalid} {
		if data, err := fs.ReadFile(root, name); err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
}
