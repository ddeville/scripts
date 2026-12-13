// Package devtools defines Linux release artifacts and their metadata.
package devtools

import (
	"fmt"
	"strings"

	"github.com/ddeville/scripts/tools/internal/devtools/arch"
)

// Tool describes one upstream Linux release artifact.
type Tool struct {
	Name    string
	Repo    string
	Pattern string
	GOARCH  string

	// By default extract just the named executable. A package root keeps
	// the whole tree beneath that directory ("." for the archive root).
	PackageRoot string
	Required    []string
	VersionArg  string
	TagPrefix   string
}

// Catalog takes the target's GOARCH or uname -m, which may differ from the downloader's.
func Catalog(target string) ([]Tool, error) {
	a, err := arch.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("select Linux builds: %w", err)
	}

	tools := []Tool{
		{
			Name:        "codex",
			Repo:        "openai/codex",
			Pattern:     "codex-package-" + a.Linux + "-unknown-linux-musl.tar.gz",
			PackageRoot: ".",
			Required:    []string{"codex-package.json", "bin/codex-exec-server"},
			TagPrefix:   "rust-",
		},
		{
			Name:    "eza",
			Repo:    "eza-community/eza",
			Pattern: "eza_" + a.Linux + "-unknown-linux-" + a.Pick("musl", "gnu") + ".tar.gz",
		},
		{
			Name:    "fd",
			Repo:    "sharkdp/fd",
			Pattern: "fd-v{version}-" + a.Linux + "-unknown-linux-musl.tar.gz",
		},
		{
			Name:    "fish",
			Repo:    "fish-shell/fish-shell",
			Pattern: "fish-{version}-linux-" + a.Linux + ".tar.xz",
		},
		{
			Name:    "fzf",
			Repo:    "junegunn/fzf",
			Pattern: "fzf-{version}-linux_" + a.Go + ".tar.gz",
		},
		{
			Name:      "jq",
			Repo:      "jqlang/jq",
			Pattern:   "jq-linux-" + a.Go,
			TagPrefix: "jq-",
		},
		{
			Name:        "nvim",
			Repo:        "neovim/neovim",
			Pattern:     "nvim-linux-" + a.Pick("x86_64", "arm64") + ".tar.gz",
			PackageRoot: "nvim-linux-" + a.Pick("x86_64", "arm64"),
			Required:    []string{"share/nvim/runtime/lua/vim"},
		},
		{
			Name:    "rg",
			Repo:    "BurntSushi/ripgrep",
			Pattern: "ripgrep-{version}-" + a.Linux + "-unknown-linux-musl.tar.gz",
		},
		{
			Name:       "tmux",
			Repo:       "tmux/tmux-builds",
			Pattern:    "tmux-{version}-linux-" + a.Pick("x86_64", "arm64") + ".tar.gz",
			VersionArg: "-V",
		},
		{
			Name:       "zmx",
			Repo:       "neurosnap/zmx",
			Pattern:    "zmx-{version}-linux-" + a.Linux + ".tar.gz",
			VersionArg: "version",
		},
	}
	for i := range tools {
		tools[i].GOARCH = a.Go
	}

	return tools, nil
}

// Version normalizes a release tag or a version reported by the executable.
func (t Tool) Version(value string) string {
	return strings.TrimPrefix(strings.TrimPrefix(value, t.TagPrefix), "v")
}

// Asset returns the upstream filename for a release tag.
func (t Tool) Asset(tag string) string {
	return strings.ReplaceAll(t.Pattern, "{version}", t.Version(tag))
}
