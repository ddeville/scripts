// Package bundle writes reproducible configuration archives.
package bundle

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

// File holds small inputs in Data or opens a generated file when packing it.
type File struct {
	Data       []byte
	Open       func() (*os.File, error)
	Executable bool
}

// Files maps relative archive paths to their contents.
type Files map[string]File

// Select keeps the requested files and the contents of requested directories.
func (files Files) Select(paths []string) Files {
	if slices.Contains(paths, ".") {
		return files
	}

	selected := make(Files)

	for name, data := range files {
		for _, path := range paths {
			if name == path || strings.HasPrefix(name, path+"/") {
				selected[name] = data
				break
			}
		}
	}

	return selected
}

// Pack writes files in a stable order with normalized permissions and timestamps.
func (files Files) Pack(dst *tar.Writer) error {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := files[name].pack(dst, name); err != nil {
			return err
		}
	}

	return nil
}

func (f File) pack(dst *tar.Writer, name string) error {
	mode := int64(0o644)
	if f.Executable {
		mode = 0o755
	}

	if f.Open == nil {
		return WriteFile(dst, name, mode, int64(len(f.Data)), bytes.NewReader(f.Data))
	}

	src, err := f.Open()
	if err != nil {
		return fmt.Errorf("open %s: %w", name, err)
	}
	defer func() { _ = src.Close() }()

	info, err := src.Stat()
	if err != nil {
		return fmt.Errorf("stat %s: %w", name, err)
	}

	return WriteFile(dst, name, mode, info.Size(), src)
}

// WriteFile adds a regular file, preserving only its name, mode and contents.
func WriteFile(dst *tar.Writer, name string, mode, size int64, src io.Reader) error {
	if err := dst.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: size}); err != nil {
		return fmt.Errorf("write header for %s: %w", name, err)
	}

	if _, err := io.Copy(dst, src); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}

	return nil
}
