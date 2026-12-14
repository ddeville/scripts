package config

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"github.com/ddeville/scripts/tools/internal/devtools"
)

// Bundle hashes the compressed bytes that will be sent over SSH.
func (c Spec) Bundle(ctx context.Context, home string, dst io.Writer) (devtools.Receipt, error) {
	hash := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(dst, hash))
	tw := tar.NewWriter(gz)

	if err := c.Pack(ctx, home, tw); err != nil {
		return devtools.Receipt{}, fmt.Errorf("pack %s: %w", c.Name, err)
	}

	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return devtools.Receipt{}, fmt.Errorf("finish %s bundle: %w", c.Name, err)
	}

	return devtools.Receipt{Digest: fmt.Sprintf("sha256:%x", hash.Sum(nil))}, nil
}
