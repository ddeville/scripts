// Package devtools installs the Linux release builds used on devboxes.
package devtools

import (
	"fmt"
	"strings"

	"github.com/ddeville/scripts/tools/internal/devtools/arch"
)

// Tool describes one upstream Linux release artifact.
type Tool struct {
	Name    string
	repo    string
	pattern string

	// By default extract just the named executable. A package root keeps
	// the whole tree beneath that directory ("." for the archive root).
	packageRoot string
	required    []string
	versionArg  string
	tagPrefix   string
}

// Catalog takes the target's GOARCH or uname -m, which may differ from the downloader's.
func Catalog(target string) ([]Tool, error) {
	a, err := arch.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("select Linux builds: %w", err)
	}

	return []Tool{
		{
			Name:        "codex",
			repo:        "openai/codex",
			pattern:     "codex-package-" + a.Linux + "-unknown-linux-musl.tar.gz",
			packageRoot: ".",
			required:    []string{"codex-package.json", "bin/codex-exec-server"},
			tagPrefix:   "rust-",
		},
		{
			Name:    "eza",
			repo:    "eza-community/eza",
			pattern: "eza_" + a.Linux + "-unknown-linux-" + a.Pick("musl", "gnu") + ".tar.gz",
		},
		{
			Name:    "fd",
			repo:    "sharkdp/fd",
			pattern: "fd-v{version}-" + a.Linux + "-unknown-linux-musl.tar.gz",
		},
		{
			Name:    "fish",
			repo:    "fish-shell/fish-shell",
			pattern: "fish-{version}-linux-" + a.Linux + ".tar.xz",
		},
		{
			Name:    "fzf",
			repo:    "junegunn/fzf",
			pattern: "fzf-{version}-linux_" + a.Go + ".tar.gz",
		},
		{
			Name:      "jq",
			repo:      "jqlang/jq",
			pattern:   "jq-linux-" + a.Go,
			tagPrefix: "jq-",
		},
		{
			Name:        "nvim",
			repo:        "neovim/neovim",
			pattern:     "nvim-linux-" + a.Pick("x86_64", "arm64") + ".tar.gz",
			packageRoot: "nvim-linux-" + a.Pick("x86_64", "arm64"),
			required:    []string{"share/nvim/runtime/lua/vim"},
		},
		{
			Name:    "rg",
			repo:    "BurntSushi/ripgrep",
			pattern: "ripgrep-{version}-" + a.Linux + "-unknown-linux-musl.tar.gz",
		},
		{
			Name:       "tmux",
			repo:       "tmux/tmux-builds",
			pattern:    "tmux-{version}-linux-" + a.Pick("x86_64", "arm64") + ".tar.gz",
			versionArg: "-V",
		},
		{
			Name:       "zmx",
			repo:       "neurosnap/zmx",
			pattern:    "zmx-{version}-linux-" + a.Linux + ".tar.gz",
			versionArg: "version",
		},
	}, nil
}

func (t Tool) version(value string) string {
	return strings.TrimPrefix(strings.TrimPrefix(value, t.tagPrefix), "v")
}

func (t Tool) asset(tag string) string {
	return strings.ReplaceAll(t.pattern, "{version}", t.version(tag))
}
