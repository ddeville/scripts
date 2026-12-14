// Package nvim builds an offline Neovim configuration from the scripts checkout.
package nvim

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type lockfile map[string]struct {
	Commit string `json:"commit"`
}

// Pack includes the tracked configuration and every plugin pinned by lazy-lock.json.
// A fixed order and normalized tar headers keep the digest independent of mtimes.
func Pack(ctx context.Context, home string, tw *tar.Writer) error {
	config := filepath.Join(home, "scripts/config/common/.config/nvim")

	plugins, err := addConfig(ctx, tw, config)
	if err != nil {
		return err
	}

	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}

	root := filepath.Join(data, "nvim", "lazy")

	for _, name := range slices.Sorted(maps.Keys(plugins)) {
		rev := plugins[name].Commit
		if err := addPlugin(ctx, tw, root, name, rev); err != nil {
			return fmt.Errorf("package %s at %s: %w", name, rev, err)
		}
	}

	return nil
}

func addConfig(ctx context.Context, tw *tar.Writer, dir string) (lockfile, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z")
	cmd.Dir = dir

	files, err := cmd.Output()
	if err != nil {
		return nil, commandError("list tracked Neovim configuration", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open Neovim configuration: %w", err)
	}
	defer func() { _ = root.Close() }()

	var plugins lockfile

	for name := range strings.SplitSeq(strings.TrimSuffix(string(files), "\x00"), "\x00") {
		data, err := root.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("read Neovim configuration %s: %w", name, err)
		}

		if name == "lazy-lock.json" {
			if err := json.Unmarshal(data, &plugins); err != nil {
				return nil, fmt.Errorf("decode lazy-lock.json: %w", err)
			}
		}

		if err := addFile(tw, name, 0o644, int64(len(data)), bytes.NewReader(data)); err != nil {
			return nil, err
		}
	}

	if _, ok := plugins["lazy.nvim"]; !ok {
		return nil, fmt.Errorf("%w: missing lazy.nvim in lazy-lock.json", os.ErrInvalid)
	}

	return plugins, nil
}

var commit = regexp.MustCompile(`^[a-f0-9]{40}$`)

func addPlugin(ctx context.Context, tw *tar.Writer, root, name, rev string) error {
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || !commit.MatchString(rev) {
		return fmt.Errorf("%w: invalid plugin name or commit", os.ErrInvalid)
	}

	cmd := exec.CommandContext(ctx, "git", "archive", "--format=tar", rev) // #nosec G204 -- Full commit ID from lazy-lock.json.
	cmd.Dir = filepath.Join(root, name)
	// Partial clones may otherwise fetch missing objects during git archive.
	cmd.Env = append(cmd.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")

	data, err := cmd.Output()
	if err != nil {
		return commandError("archive local plugin checkout", err)
	}

	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("read git archive: %w", err)
		}

		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}

		if h.Typeflag != tar.TypeReg || !fs.ValidPath(h.Name) {
			return fmt.Errorf("%w: unsupported plugin entry %q", os.ErrInvalid, h.Name)
		}

		if err := addFile(tw, ".offline/"+name+"/"+h.Name, h.Mode&0o755, h.Size, tr); err != nil {
			return err
		}
	}
}

func addFile(tw *tar.Writer, name string, mode, size int64, r io.Reader) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: size}); err != nil {
		return fmt.Errorf("write header for %s: %w", name, err)
	}

	if _, err := io.Copy(tw, r); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}

	return nil
}

func commandError(action string, err error) error {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && len(exit.Stderr) != 0 {
		return fmt.Errorf("%s: %w: %s", action, err, strings.TrimSpace(string(exit.Stderr)))
	}

	return fmt.Errorf("%s: %w", action, err)
}
