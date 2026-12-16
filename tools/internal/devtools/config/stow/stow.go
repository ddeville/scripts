// Package stow collects the Linux configuration selected by GNU Stow.
package stow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
)

// Source selects a home-relative root from a Stow tree in the scripts checkout.
type Source struct {
	Tree string
	Root string
}

// Collect stages the Linux packages once per tree, even when the host runs macOS.
func Collect(ctx context.Context, home string, sources []Source) (map[Source]bundle.Files, error) {
	snapshots := make(map[Source]bundle.Files, len(sources))
	trees := make(map[string]map[string]bundle.Files)

	for _, source := range sources {
		if trees[source.Tree] == nil {
			trees[source.Tree] = make(map[string]bundle.Files)
		}

		files := make(bundle.Files)
		trees[source.Tree][source.Root] = files
		snapshots[source] = files
	}

	for _, tree := range slices.Sorted(maps.Keys(trees)) {
		if err := stage(ctx, filepath.Join(home, "scripts", tree), trees[tree]); err != nil {
			return nil, fmt.Errorf("stage %s: %w", tree, err)
		}
	}

	return snapshots, nil
}

func stage(ctx context.Context, dir string, roots map[string]bundle.Files) error {
	packages := []string{"common", "linux"}

	if info, err := os.Stat(filepath.Join(dir, "openai")); err == nil && info.IsDir() {
		packages = append(packages, "openai")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect openai package: %w", err)
	}

	target, err := os.MkdirTemp("", "devbox-stow-*")
	if err != nil {
		return fmt.Errorf("create Stow target: %w", err)
	}
	defer func() { _ = os.RemoveAll(target) }()

	args := append([]string{"--no-folding", "--dir", dir, "--target", target}, packages...)
	cmd := exec.CommandContext(ctx, "stow", args...) // #nosec G204 -- Fixed packages and a private staging directory.
	// Isolate staging from .stowrc in the caller's working directory and home.
	cmd.Dir = target
	cmd.Env = append(cmd.Environ(), "HOME="+target)

	if out, err := cmd.CombinedOutput(); err != nil {
		if len(out) == 0 {
			return fmt.Errorf("run Stow: %w", err)
		}

		return fmt.Errorf("run Stow: %w: %s", err, strings.TrimSpace(string(out)))
	}

	for _, pkg := range packages {
		if err := collect(ctx, filepath.Join(dir, pkg), target, roots); err != nil {
			return fmt.Errorf("collect %s: %w", pkg, err)
		}
	}

	return nil
}

func collect(ctx context.Context, pkg, target string, configs map[string]bundle.Files) error {
	// The optional openai package is a symlink into a separate Git checkout.
	dir, err := filepath.EvalSymlinks(pkg)
	if err != nil {
		return fmt.Errorf("resolve package: %w", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open package: %w", err)
	}
	defer func() { _ = root.Close() }()

	cmd := exec.CommandContext(ctx, "git", "--literal-pathspecs", "ls-files", "-z", "--")
	cmd.Dir = dir

	for path := range configs {
		cmd.Args = append(cmd.Args, path)
	}

	list, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("list tracked files: %w", err)
	}

	for path := range strings.SplitSeq(string(list), "\x00") {
		if path == "" {
			continue
		}

		// A different package can supply the same path when this one ignores it.
		source, err := filepath.EvalSymlinks(filepath.Join(target, path))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return fmt.Errorf("resolve staged %s: %w", path, err)
		}

		if source != filepath.Join(dir, path) {
			continue
		}

		info, err := root.Lstat(path)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, err)
		}

		if !info.Mode().IsRegular() {
			continue
		}

		data, err := root.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}

		for base, files := range configs {
			if rel, ok := strings.CutPrefix(path, base+"/"); ok {
				files[rel] = bundle.File{Data: data, Executable: info.Mode()&0o100 != 0}
			}
		}
	}

	return nil
}
