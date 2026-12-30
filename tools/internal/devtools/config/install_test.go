package config_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/config"
	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
	"github.com/ddeville/scripts/tools/internal/git/testgit"
)

func TestNvimFetchesAndCachesPinnedPlugin(t *testing.T) {
	testgit.Isolate(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")

	// Point a fresh workstation at a local upstream that has moved past the pin.
	upstream := t.TempDir()
	testgit.Run(t, upstream, "init", "--template=")
	testgit.Run(t, upstream, "config", "--global", "url.file://"+upstream+".insteadOf", "https://github.com/folke/lazy.nvim.git")

	for _, version := range []string{"pinned", "newer"} {
		if err := os.WriteFile(filepath.Join(upstream, "init.lua"), []byte(version), 0o600); err != nil {
			t.Fatal(err)
		}

		testgit.Run(t, upstream, "add", "init.lua")
		testgit.Run(t, upstream, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-m", version)
	}

	pin := testgit.Run(t, upstream, "rev-parse", "HEAD~1")
	spec := catalogSpec(t, "nvim")
	files := bundle.Files{
		"lazy-lock.json":      {Data: []byte(`{"lazy.nvim":{"commit":"` + pin + `"}}`)},
		"lua/config/lazy.lua": {Data: []byte(`return { 'folke/lazy.nvim' }`)},
	}

	apply(t, home, spec, files)
	checkFile(t, home, ".config/nvim/.offline/lazy.nvim/init.lua", "pinned")

	// A second devbox should get the same pinned files without contacting the upstream.
	t.Setenv("GIT_ALLOW_PROTOCOL", "")

	other := t.TempDir()
	apply(t, other, spec, files)
	checkFile(t, other, ".config/nvim/.offline/lazy.nvim/init.lua", "pinned")
}

func TestUnmanagedLink(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec := config.Spec{Name: "sample", Root: ".sample", Links: []string{"guide", "skills"}}
	root := filepath.Join(home, spec.Root)

	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(root, "skills")
	if err := os.Symlink("elsewhere", path); err != nil {
		t.Fatal(err)
	}

	if _, err := install.Open(home, spec); err == nil {
		t.Fatal("accepted an unrelated symlink")
	}

	if got := readLink(t, path); got != "elsewhere" {
		t.Fatalf("unrelated link changed to %s", got)
	}
}

func TestScriptsUpgrade(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec := catalogSpec(t, "scripts")
	files := bundle.Files{
		"bin/tool":  {Data: []byte("first"), Executable: true},
		"lib/utils": {Data: []byte("helpers")},
	}
	apply(t, home, spec, files)

	root := filepath.Join(home, ".local")
	command := filepath.Join(root, "bin/tool")
	library := filepath.Join(root, "lib/utils")
	local := filepath.Join(root, "bin/local")

	if err := os.Symlink("/bin/sh", local); err != nil {
		t.Fatal(err)
	}

	checkFile(t, root, "lib/utils", "helpers")

	if info, err := os.Stat(library); err != nil || info.Mode()&0o111 != 0 {
		t.Fatalf("expected a non-executable library: %v, %v", info, err)
	}

	if err := os.Chmod(command, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, status, err := install.Inspect(t.Context(), home, spec); err != nil || status.Problem == "" {
		t.Fatalf("expected a missing executable bit to fail inspection: %+v, %v", status, err)
	}

	delete(files, "lib/utils")
	files["bin/tool"] = bundle.File{Data: []byte("updated"), Executable: true}
	apply(t, home, spec, files)

	checkFile(t, root, "bin/tool", "updated")

	if info, err := os.Stat(command); err != nil || info.Mode()&0o100 == 0 {
		t.Fatalf("expected executable command: %v, %v", info, err)
	}

	if _, err := os.Lstat(library); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("obsolete library link remains: %v", err)
	}

	if got := readLink(t, local); got != "/bin/sh" {
		t.Fatalf("unrelated symlink changed to %s", got)
	}
}

func TestLinkOutsideHome(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec := config.Spec{Name: "sample", Root: ".sample", Links: []string{"guide"}}

	if err := os.Symlink(t.TempDir(), filepath.Join(home, spec.Root)); err != nil {
		t.Fatal(err)
	}

	if _, err := install.Open(home, spec); err == nil {
		t.Fatal("accepted a destination outside the home directory")
	}
}

func TestConflictAfterInspection(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec := config.Spec{Name: "sample", Root: ".sample", Links: []string{"first", "second"}}
	files := bundle.Files{"first": {}, "second": {}}

	target, err := install.Open(home, spec)
	if err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(home, spec.Root)
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, "second"), []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}

	r, path := artifact(t, home, spec, files)
	if err := target.Install(t.Context(), r, path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected a conflict, got %v", err)
	}

	if _, err := os.Lstat(filepath.Join(root, "first")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial installation: %v", err)
	}

	checkFile(t, root, "second", "local")
}

func TestInvalidLinks(t *testing.T) {
	t.Parallel()

	for _, links := range [][]string{{"../escape"}, {".", "guide"}, {"skills", "skills/team"}} {
		spec := config.Spec{Name: "sample", Links: links}
		if _, err := install.Open(t.TempDir(), spec); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("links %q: expected invalid layout, got %v", links, err)
		}
	}
}

func catalogSpec(t *testing.T, name string) config.Spec {
	t.Helper()

	for _, spec := range config.Catalog() {
		if spec.Name == name {
			return spec
		}
	}

	t.Fatalf("missing %s configuration", name)

	return config.Spec{}
}

func checkFile(t *testing.T, root, name, want string) {
	t.Helper()

	data, err := fs.ReadFile(os.DirFS(root), name)
	if err != nil || string(data) != want {
		t.Fatalf("%s = %q, %v, want %q", name, data, err, want)
	}
}

func apply(t *testing.T, home string, spec config.Spec, files bundle.Files) {
	t.Helper()

	target, err := install.Open(home, spec)
	if err != nil {
		t.Fatal(err)
	}

	r, path := artifact(t, home, spec, files)
	if err := target.Install(t.Context(), r, path); err != nil {
		t.Fatal(err)
	}

	if _, status, err := install.Inspect(t.Context(), home, spec); err != nil || status.Problem != "" || status.Receipt != r {
		t.Fatalf("inspect installed %s: %+v, %v, want receipt %+v", spec.Name, status, err, r)
	}
}

func artifact(t *testing.T, home string, spec config.Spec, files bundle.Files) (devtools.Receipt, string) {
	t.Helper()

	f, err := os.CreateTemp(t.TempDir(), "artifact")
	if err != nil {
		t.Fatal(err)
	}

	r, err := spec.Bundle(t.Context(), home, files, f)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}

	return r, f.Name()
}

func readLink(t *testing.T, path string) string {
	t.Helper()

	target, err := os.Readlink(path)
	if err != nil {
		t.Fatal(err)
	}

	return target
}
