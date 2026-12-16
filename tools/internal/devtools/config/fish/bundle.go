// Package fish bundles the Fish scripts and their startup hook.
package fish

import (
	"archive/tar"
	"context"
	_ "embed"
	"fmt"
	"maps"
	"os"

	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
)

// Entry is the only file linked into the user's Fish directory.
const Entry = "conf.d/devbox.fish"

//go:embed devbox.fish
var startup []byte

// Pack adds the startup hook to the Fish configuration.
func Pack(_ context.Context, _ string, files bundle.Files, dst *tar.Writer) error {
	if _, ok := files[Entry]; ok {
		return fmt.Errorf("%w: %s is reserved for the Fish startup hook", os.ErrExist, Entry)
	}

	files = maps.Clone(files)
	files[Entry] = bundle.File{Data: startup}

	if err := files.Pack(dst); err != nil {
		return fmt.Errorf("pack Fish configuration: %w", err)
	}

	return nil
}
