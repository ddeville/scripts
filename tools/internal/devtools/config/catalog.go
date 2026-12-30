// Package config defines the configurations available to devbox profiles.
package config

import (
	"archive/tar"
	"cmp"
	"context"
	"path/filepath"
	"regexp"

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

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// ValidName restricts profile and configuration names to a single path component.
func ValidName(name string) bool {
	return validName.MatchString(name)
}

// Named links a directory under ~/.config unless it needs special handling.
func Named(name string) Spec {
	switch name {
	case "codex":
		return Spec{
			Name:          name,
			Root:          ".codex",
			Links:         []string{"AGENTS.md", "skills/personal"},
			OptionalLinks: []string{"skills/openai"},
			Settings:      &install.Settings{Source: "config.shared.toml", Path: "config.toml", Merge: codex.Merge},
		}
	case "fish":
		return Spec{Name: name, Links: []string{fish.Entry}, Pack: fish.Pack}
	case "nvim":
		return Spec{Name: name, Links: []string{"."}, Pack: nvim.Pack}
	default:
		return Spec{Name: name, Links: []string{"."}}
	}
}

// Bin links the scripts and libraries from the repository's bin tree.
func Bin() Spec {
	return Spec{Name: "bin", Tree: "bin", Root: ".local", SharedDirs: []string{"bin", "lib"}}
}
