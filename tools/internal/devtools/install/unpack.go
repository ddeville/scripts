package install

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ddeville/scripts/tools/internal/devtools"
)

func unpack(ctx context.Context, pkg Package, r devtools.Receipt, artifact, dir string) error {
	src, err := os.Open(artifact) // #nosec G304 -- The installer supplies a local cache or staging path.
	if err != nil {
		return fmt.Errorf("open artifact: %w", err)
	}
	defer func() { _ = src.Close() }()

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open installation directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := pkg.Unpack(ctx, r, root, src); err != nil {
		return fmt.Errorf("unpack %s: %w", pkg.ID().Name, err)
	}

	return nil
}

// EntryFunc reads one regular file from a tar stream before the next header.
type EntryFunc func(h *tar.Header, src io.Reader) error

// ExtractGzip decompresses a gzip-compressed tar archive.
func ExtractGzip(src io.Reader, extract EntryFunc) error {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return fmt.Errorf("open gzip stream: %w", err)
	}
	defer func() { _ = gz.Close() }()

	return ExtractTar(gz, extract)
}

// ExtractTar visits regular files in archive order.
func ExtractTar(src io.Reader, extract EntryFunc) error {
	files := tar.NewReader(src)
	for {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			// Read past tar's end marker so the decompressor can finish.
			if _, err := io.Copy(io.Discard, src); err != nil {
				return fmt.Errorf("finish archive: %w", err)
			}

			return nil
		}

		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}

		if header.Typeflag != tar.TypeReg {
			continue
		}

		if err := extract(header, files); err != nil {
			return err
		}
	}
}

// ExtractFile creates a new file beneath the staging root.
func ExtractFile(root *os.Root, path string, src io.Reader, mode os.FileMode) error {
	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}

	f, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}

	_, err = io.Copy(f, src)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return fmt.Errorf("extract %s: %w", path, errors.Join(err, closeErr))
	}

	return nil
}
