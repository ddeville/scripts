// Package tool defines the Linux executables available to devbox profiles.
package tool

import "github.com/ddeville/scripts/tools/internal/devtools/arch"

// Spec describes one upstream Linux release artifact.
type Spec struct {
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

// Variants groups each tool's release assets across all supported architectures.
func Variants() map[string][]Spec {
	tools := make(map[string][]Spec)

	for _, cpu := range arch.Supported() {
		for _, t := range Catalog(cpu) {
			tools[t.Name] = append(tools[t.Name], t)
		}
	}

	return tools
}

// Catalog selects release assets for the target machine.
func Catalog(a arch.Names) []Spec {
	tools := []Spec{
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

	return tools
}
