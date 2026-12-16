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

	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
)

type lockfile map[string]struct {
	Commit string `json:"commit"`
}

// Pack includes the stowed configuration and every plugin pinned by lazy-lock.json.
// A fixed order and normalized tar headers keep the digest independent of mtimes.
func Pack(ctx context.Context, home string, files bundle.Files, tw *tar.Writer) error {
	var plugins lockfile
	if err := json.Unmarshal(files["lazy-lock.json"].Data, &plugins); err != nil {
		return fmt.Errorf("decode lazy-lock.json: %w", err)
	}

	if _, ok := plugins["lazy.nvim"]; !ok {
		return fmt.Errorf("%w: missing lazy.nvim in lazy-lock.json", os.ErrInvalid)
	}

	if err := files.Pack(tw); err != nil {
		return fmt.Errorf("pack Neovim configuration: %w", err)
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

		if err := bundle.WriteFile(tw, ".offline/"+name+"/"+h.Name, h.Mode&0o755, h.Size, tr); err != nil {
			return fmt.Errorf("pack plugin: %w", err)
		}
	}
}

func commandError(action string, err error) error {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && len(exit.Stderr) != 0 {
		return fmt.Errorf("%s: %w: %s", action, err, strings.TrimSpace(string(exit.Stderr)))
	}

	return fmt.Errorf("%s: %w", action, err)
}
