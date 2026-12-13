package devtools

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func (t Tool) unpack(ctx context.Context, artifact, dir string) error {
	src, err := os.Open(artifact) // #nosec G304 -- Verified artifact in the user's download cache.
	if err != nil {
		return fmt.Errorf("open artifact: %w", err)
	}
	defer func() { _ = src.Close() }()

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open installation directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	switch {
	case strings.HasSuffix(t.pattern, ".tar.gz"):
		gz, err := gzip.NewReader(src)
		if err != nil {
			return fmt.Errorf("open gzip stream: %w", err)
		}
		defer func() { _ = gz.Close() }()

		return t.extractTar(root, gz)
	case strings.HasSuffix(t.pattern, ".tar.xz"):
		cmd := exec.CommandContext(ctx, "xz", "-dc")
		cmd.Stdin = src

		stream, err := cmd.StdoutPipe()
		if err != nil {
			return fmt.Errorf("open xz stream: %w", err)
		}

		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start xz: %w", err)
		}

		err = t.extractTar(root, stream)
		_ = stream.Close()

		if waitErr := cmd.Wait(); err != nil || waitErr != nil {
			return fmt.Errorf("extract tar.xz: %w", errors.Join(err, waitErr))
		}

		return nil
	default:
		return extractFile(root, filepath.Join("bin", t.Name), src, 0o755)
	}
}

func (t Tool) extractTar(root *os.Root, src io.Reader) error {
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

		name, ok := t.installPath(header.Name)
		if !ok {
			continue
		}

		if err := extractFile(root, name, files, header.FileInfo().Mode().Perm()&0o755); err != nil {
			return err
		}
	}
}

func (t Tool) installPath(name string) (string, bool) {
	name = strings.TrimPrefix(name, "./")

	switch t.packageRoot {
	case "":
		return filepath.Join("bin", t.Name), filepath.Base(name) == t.Name
	case ".":
		return name, true
	default:
		return strings.CutPrefix(name, t.packageRoot+"/")
	}
}

func extractFile(root *os.Root, path string, src io.Reader, mode os.FileMode) error {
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
