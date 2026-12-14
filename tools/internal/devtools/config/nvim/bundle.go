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

type selection struct {
	Root    string            `json:"root"`
	Plugins map[string]string `json:"plugins"`
}

// Pack includes tracked configuration files and the locked plugin trees.
// A fixed order and normalized tar headers keep the digest independent of mtimes.
func Pack(ctx context.Context, home string, tw *tar.Writer) error {
	scripts := filepath.Join(home, "scripts")
	config := filepath.Join(scripts, "config/common/.config/nvim")
	script := filepath.Join(scripts, "tools/internal/devtools/config/nvim/plugins.lua")

	cmd := exec.CommandContext(ctx, "nvim", "-l", script, config) // #nosec G204 -- Local resolver in the scripts checkout.
	cmd.Env = append(cmd.Environ(), "NVIM_APPNAME=nvim", "NVIM_LOG_FILE="+os.DevNull)

	out, err := cmd.Output()
	if err != nil {
		return commandError("resolve offline Neovim plugins", err)
	}

	var selected selection
	if err := json.Unmarshal(out, &selected); err != nil {
		return fmt.Errorf("decode Neovim plugin selection: %w", err)
	}

	if err := addConfig(ctx, tw, config); err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(selected.Plugins)) {
		rev := selected.Plugins[name]
		if err := addPlugin(ctx, tw, selected.Root, name, rev); err != nil {
			return fmt.Errorf("package %s at %s: %w", name, rev, err)
		}
	}

	return nil
}

func addConfig(ctx context.Context, tw *tar.Writer, dir string) error {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z")
	cmd.Dir = dir

	files, err := cmd.Output()
	if err != nil {
		return commandError("list tracked Neovim configuration", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open Neovim configuration: %w", err)
	}
	defer func() { _ = root.Close() }()

	for name := range strings.SplitSeq(strings.TrimSuffix(string(files), "\x00"), "\x00") {
		data, err := root.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read Neovim configuration %s: %w", name, err)
		}

		if err := addFile(tw, name, 0o644, int64(len(data)), bytes.NewReader(data)); err != nil {
			return err
		}
	}

	return nil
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
