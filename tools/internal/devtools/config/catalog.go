// Package config defines the configurations available to devbox profiles.
package config

import (
	"archive/tar"
	"context"

	"github.com/ddeville/scripts/tools/internal/devtools/config/nvim"
)

// Spec describes the files to install under ~/.config/<name>.
type Spec struct {
	Name     string
	Required []string
	Pack     func(ctx context.Context, home string, dst *tar.Writer) error
}

// Catalog is the shared allowlist for profile selection and remote installation.
func Catalog() []Spec {
	return []Spec{
		{
			Name:     "nvim",
			Required: []string{"init.lua", "lazy-lock.json", ".offline/lazy.nvim/lua/lazy/init.lua"},
			Pack:     nvim.Pack,
		},
	}
}
