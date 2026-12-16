// Package config defines the configurations available to devbox profiles.
package config

import (
	"archive/tar"
	"cmp"
	"context"
	"path/filepath"

	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
	"github.com/ddeville/scripts/tools/internal/devtools/config/codex"
	"github.com/ddeville/scripts/tools/internal/devtools/config/fish"
	"github.com/ddeville/scripts/tools/internal/devtools/config/nvim"
	"github.com/ddeville/scripts/tools/internal/devtools/config/stow"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
)

// Spec describes a configuration and the paths it owns in the user's home.
type Spec struct {
	Name          string
	Tree          string   // Stow directory in the checkout. Defaults to config.
	Root          string   // Home-relative directory. Defaults to .config/<name>.
	Links         []string // Relative files or directories. "." owns the entire root.
	OptionalLinks []string // Exposed only when present in the bundle.
	SharedDirs    []string // Link each child alongside existing files.
	Settings      *install.Settings

	// Pack receives the full source tree. The default packs the declared paths.
	Pack func(ctx context.Context, home string, files bundle.Files, dst *tar.Writer) error
}

// Source identifies the package tree and home-relative directory to collect.
func (c Spec) Source() stow.Source {
	return stow.Source{
		Tree: cmp.Or(c.Tree, "config"),
		Root: cmp.Or(c.Root, filepath.Join(".config", c.Name)),
	}
}

// Catalog is the shared allowlist for profile selection and remote installation.
func Catalog() []Spec {
	return []Spec{
		{
			Name:          "codex",
			Root:          ".codex",
			Links:         []string{"AGENTS.md", "skills/personal"},
			OptionalLinks: []string{"skills/openai"},
			Settings:      &install.Settings{Source: "config.shared.toml", Path: "config.toml", Merge: codex.Merge},
		},
		{Name: "fish", Links: []string{fish.Entry}, Pack: fish.Pack},
		{Name: "nvim", Links: []string{"."}, Pack: nvim.Pack},
		{Name: "ripgrep", Links: []string{"."}},
		{Name: "scripts", Tree: "bin", Root: ".local", SharedDirs: []string{"bin", "lib"}},
	}
}
