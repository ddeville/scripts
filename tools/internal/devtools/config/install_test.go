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
)

func TestSharedRoot(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec := config.Spec{Name: "sample", Root: ".sample", Links: []string{"guide", "skills/team"}}
	files := bundle.Files{
		"guide":             {Data: []byte("first")},
		"skills/team/skill": {Data: []byte("first")},
		"skills/team-local": {Data: []byte("unrelated")},
	}
	root := filepath.Join(home, spec.Root)
	current := filepath.Join(home, ".local/share/devbox/configs/sample/current")

	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, "state"), []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}

	apply(t, home, spec, files)

	guide := filepath.Join(root, "guide")

	original, err := os.Lstat(guide)
	if err != nil {
		t.Fatal(err)
	}

	first := readLink(t, current)
	if _, err := os.Stat(filepath.Join(current, "skills/team-local")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected file outside the selected subtree: %v", err)
	}

	files["guide"] = bundle.File{Data: []byte("second")}
	files["skills/team/skill"] = bundle.File{Data: []byte("second")}
	apply(t, home, spec, files)

	if readLink(t, current) == first {
		t.Fatal("current still points to the first version")
	}

	if updated, err := os.Lstat(guide); err != nil || !os.SameFile(original, updated) {
		t.Fatalf("update replaced the public link: %v", err)
	}

	for _, name := range spec.Links {
		if got := readLink(t, filepath.Join(root, name)); got != filepath.Join(current, name) {
			t.Fatalf("%s points to %s", name, got)
		}
	}

	for name, want := range map[string]string{"guide": "second", "skills/team/skill": "second", "state": "local"} {
		got, err := fs.ReadFile(os.DirFS(root), name)
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}

	if err := os.Remove(guide); err != nil {
		t.Fatal(err)
	}

	if _, status, err := install.Inspect(t.Context(), home, spec); err != nil || status.Problem == "" {
		t.Fatalf("missing public link: %+v, %v", status, err)
	}

	apply(t, home, spec, files)

	if _, status, err := install.Inspect(t.Context(), home, spec); err != nil || status.Problem != "" {
		t.Fatalf("after repair: %+v, %v", status, err)
	}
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

func TestSharedDirectories(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	spec := config.Spec{Name: "scripts", Root: ".local", SharedDirs: []string{"bin", "lib"}}
	files := bundle.Files{
		"bin/tool":  {Data: []byte("first"), Executable: true},
		"lib/utils": {Data: []byte("helpers")},
	}
	apply(t, home, spec, files)

	root := filepath.Join(home, spec.Root)
	command := filepath.Join(root, "bin/tool")
	library := filepath.Join(root, "lib/utils")
	local := filepath.Join(root, "bin/local")

	if err := os.Symlink("/bin/sh", local); err != nil {
		t.Fatal(err)
	}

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

	data, err := fs.ReadFile(os.DirFS(root), "second")
	if err != nil || string(data) != "local" {
		t.Fatalf("user file = %q, %v", data, err)
	}
}

func TestInvalidLinks(t *testing.T) {
	t.Parallel()

	for _, links := range [][]string{nil, {"../escape"}, {".", "guide"}, {"skills", "skills/team"}} {
		spec := config.Spec{Name: "sample", Links: links}
		if _, err := install.Open(t.TempDir(), spec); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("links %q: expected invalid layout, got %v", links, err)
		}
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
