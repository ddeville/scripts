// Package bundle writes reproducible configuration archives.
package bundle

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// File retains the executable bit without copying host-specific permissions.
type File struct {
	Data       []byte
	Executable bool
}

// Files is a snapshot keyed by paths relative to a single configuration directory.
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
		file := files[name]
		mode := int64(0o644)

		if file.Executable {
			mode = 0o755
		}

		if err := WriteFile(dst, name, mode, int64(len(file.Data)), bytes.NewReader(file.Data)); err != nil {
			return err
		}
	}

	return nil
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
