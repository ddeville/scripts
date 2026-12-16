package config

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
)

// Bundle hashes the compressed bytes that will be sent over SSH.
func (c Spec) Bundle(ctx context.Context, home string, files bundle.Files, dst io.Writer) (devtools.Receipt, error) {
	if c.Pack == nil {
		paths := slices.Concat(c.Links, c.OptionalLinks, c.SharedDirs)
		if c.Settings != nil {
			paths = append(paths, c.Settings.Source)
		}

		files = files.Select(paths)
	}

	if len(files) == 0 {
		return devtools.Receipt{}, fmt.Errorf("%w: no files for %s", os.ErrNotExist, c.Name)
	}

	hash := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(dst, hash))
	tw := tar.NewWriter(gz)

	var err error
	if c.Pack == nil {
		err = files.Pack(tw)
	} else {
		err = c.Pack(ctx, home, files, tw)
	}

	if err != nil {
		return devtools.Receipt{}, fmt.Errorf("pack %s: %w", c.Name, err)
	}

	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return devtools.Receipt{}, fmt.Errorf("finish %s bundle: %w", c.Name, err)
	}

	return devtools.Receipt{Digest: fmt.Sprintf("sha256:%x", hash.Sum(nil))}, nil
}
