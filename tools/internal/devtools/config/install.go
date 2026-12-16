package config

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
)

var errInvalidConfig = errors.New("invalid configuration")

type fileRecord struct {
	Size       int64 `json:"size"`
	Executable bool  `json:"executable,omitempty"`
}

// ID distinguishes the configuration from a tool with the same name.
func (c Spec) ID() install.ID { return install.ID{Kind: "config", Name: c.Name} }

func (c Spec) dir() string { return filepath.Join("config", c.Name) }

// Layout keeps the receipt and manifest outside the linked configuration.
func (c Spec) Layout() install.Layout {
	return install.Layout{
		Parent:        filepath.Join("configs", c.Name),
		Entry:         c.dir(),
		Root:          c.Source().Root,
		Links:         c.Links,
		OptionalLinks: c.OptionalLinks,
		SharedDirs:    c.SharedDirs,
		Settings:      c.Settings,
	}
}

// Version validates the digest and shortens it for display and directory names.
func (c Spec) Version(r devtools.Receipt) (string, error) {
	if r.Tag != "" || !devtools.ValidDigest(r.Digest) {
		return "", fmt.Errorf("%w: expected a configuration digest", errInvalidConfig)
	}

	return strings.TrimPrefix(r.Digest, "sha256:")[:12], nil
}

// Unpack extracts the bundle and records the files to check on subsequent runs.
func (c Spec) Unpack(_ context.Context, _ devtools.Receipt, root *os.Root, src *os.File) error {
	if err := root.MkdirAll(c.dir(), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	files, err := root.OpenRoot(c.dir())
	if err != nil {
		return fmt.Errorf("open config directory: %w", err)
	}
	defer func() { _ = files.Close() }()

	manifest := make(map[string]fileRecord)

	err = install.ExtractGzip(src, func(h *tar.Header, data io.Reader) error {
		if err := install.ExtractFile(files, h.Name, data, h.FileInfo().Mode().Perm()&0o755); err != nil {
			return fmt.Errorf("extract config file: %w", err)
		}

		manifest[h.Name] = fileRecord{Size: h.Size, Executable: h.Mode&0o100 != 0}

		return nil
	})
	if err != nil {
		return fmt.Errorf("read %s bundle: %w", c.Name, err)
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode config manifest: %w", err)
	}

	if err := root.WriteFile("files.json", data, 0o600); err != nil {
		return fmt.Errorf("write config manifest: %w", err)
	}

	return nil
}

// Verify checks each installed file against the bundle manifest.
func (c Spec) Verify(_ context.Context, dir, _ string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open configuration: %w", err)
	}
	defer func() { _ = root.Close() }()

	data, err := root.ReadFile("files.json")
	if err != nil {
		return fmt.Errorf("read config manifest: %w", err)
	}

	var manifest map[string]fileRecord

	// Size-only manifests can still verify their original guarantees.
	var sizes map[string]int64
	if err := json.Unmarshal(data, &manifest); err != nil {
		if json.Unmarshal(data, &sizes) != nil {
			return fmt.Errorf("decode config manifest: %w", err)
		}

		manifest = make(map[string]fileRecord, len(sizes))
		for name, size := range sizes {
			manifest[name] = fileRecord{Size: size}
		}
	}

	files, err := root.OpenRoot(c.dir())
	if err != nil {
		return fmt.Errorf("open config files: %w", err)
	}
	defer func() { _ = files.Close() }()

	for _, link := range c.Links {
		if _, err := files.Lstat(link); err != nil {
			return fmt.Errorf("check exported path %s: %w", link, err)
		}
	}

	for name, want := range manifest {
		info, err := files.Lstat(name)
		if err != nil {
			return fmt.Errorf("check config file %s: %w", name, err)
		}

		executable := info.Mode()&0o100 != 0
		if !info.Mode().IsRegular() || info.Size() != want.Size || (sizes == nil && executable != want.Executable) {
			return fmt.Errorf("%w: unexpected config file %s", errInvalidConfig, name)
		}
	}

	return nil
}
