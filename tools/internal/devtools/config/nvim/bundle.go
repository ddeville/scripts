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

	for _, name := range slices.Sorted(maps.Keys(plugins)) {
		rev := plugins[name].Commit

		data, err := pluginArchive(ctx, home, files, name, rev)
		if err == nil {
			err = addPlugin(tw, name, data)
		}

		if err != nil {
			return fmt.Errorf("package %s at %s: %w", name, rev, err)
		}
	}

	return nil
}

var commit = regexp.MustCompile(`^[a-f0-9]{40}$`)

func pluginArchive(ctx context.Context, home string, files bundle.Files, name, rev string) ([]byte, error) {
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || !commit.MatchString(rev) {
		return nil, fmt.Errorf("%w: invalid plugin name or commit", os.ErrInvalid)
	}

	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}

	checkout := filepath.Join(data, "nvim", "lazy", name)
	if archive, err := gitArchive(ctx, checkout, rev); err == nil {
		return archive, nil
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("find plugin cache: %w", err)
	}

	dir := filepath.Join(cache, "devbox", "nvim", name)
	if archive, err := gitArchive(ctx, dir, rev); err == nil {
		return archive, nil
	}

	repo, err := pluginRepo(ctx, checkout, files, name)
	if err != nil {
		return nil, err
	}

	// Fetch into a separate bare repository to leave Lazy's working tree and history alone.
	init := exec.CommandContext(ctx, "git", "init", "--bare", "--quiet", dir) // #nosec G204 -- Validated plugin name under the cache directory.
	if _, err := init.Output(); err != nil {
		return nil, commandError("initialize plugin cache", err)
	}

	fetch := exec.CommandContext(ctx, "git", "fetch", "--depth=1", "--no-tags", "--", repo, rev+":refs/pins/"+rev) // #nosec G204 -- Full commit ID and separate repository argument.
	fetch.Dir = dir
	fetch.Env = append(fetch.Environ(), "GIT_TERMINAL_PROMPT=0")

	if _, err := fetch.Output(); err != nil {
		return nil, commandError("fetch pinned plugin", err)
	}

	return gitArchive(ctx, dir, rev)
}

// lazy-lock.json omits URLs. For a missing checkout, use the 'owner/repo'
// declarations in the bundled Lazy specs without running the user's Lua.
var githubRepo = regexp.MustCompile(`['"]([a-zA-Z0-9_.-]+)/([a-zA-Z0-9_.-]+)['"]`)

func pluginRepo(ctx context.Context, checkout string, files bundle.Files, name string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = checkout

	if out, err := cmd.Output(); err == nil {
		return strings.TrimSpace(string(out)), nil
	}

	var repo string

	for path, file := range files {
		plugin := strings.HasPrefix(path, "lua/config/plugins/") && strings.HasSuffix(path, ".lua")
		if path != "lua/config/lazy.lua" && !plugin {
			continue
		}

		for _, match := range githubRepo.FindAllStringSubmatch(string(file.Data), -1) {
			if match[2] != name {
				continue
			}

			url := "https://github.com/" + match[1] + "/" + name + ".git"
			if repo != "" && repo != url {
				return "", fmt.Errorf("%w: multiple repositories declared for %s", os.ErrInvalid, name)
			}

			repo = url
		}
	}

	if repo == "" {
		return "", fmt.Errorf("%w: no repository found for %s", os.ErrNotExist, name)
	}

	return repo, nil
}

func gitArchive(ctx context.Context, dir, rev string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "archive", "--format=tar", rev) // #nosec G204 -- Full commit ID from lazy-lock.json.
	cmd.Dir = dir
	// Partial clones may otherwise fetch missing objects during git archive.
	cmd.Env = append(cmd.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")

	data, err := cmd.Output()
	if err != nil {
		return nil, commandError("archive plugin", err)
	}

	return data, nil
}

func addPlugin(tw *tar.Writer, name string, data []byte) error {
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
