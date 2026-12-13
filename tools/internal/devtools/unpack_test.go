//nolint:testpackage // Test the archive boundary without a network download.
package devtools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestUnpackNeovim(t *testing.T) {
	t.Parallel()

	const prefix = "nvim-linux-arm64"

	tool := catalogTool(t, "aarch64", "nvim")

	var archive bytes.Buffer

	gz := gzip.NewWriter(&archive)
	files := tar.NewWriter(gz)

	for _, name := range []string{"bin/nvim", "share/nvim/runtime/init.lua", "../escaped"} {
		if err := files.WriteHeader(&tar.Header{Name: prefix + "/" + name, Mode: 0o755, Size: 3}); err != nil {
			t.Fatal(err)
		}

		if _, err := files.Write([]byte("vim")); err != nil {
			t.Fatal(err)
		}
	}

	if err := files.Close(); err != nil {
		t.Fatal(err)
	}

	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	parent := t.TempDir()
	artifact := filepath.Join(parent, "archive")
	dir := filepath.Join(parent, "install")

	if err := os.WriteFile(artifact, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := tool.unpack(t.Context(), artifact, dir); err == nil {
		t.Fatal("accepted traversal outside the installation")
	}

	for _, name := range []string{"bin/nvim", "share/nvim/runtime/init.lua"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Size() != 3 {
			t.Fatalf("missing or incomplete package file %s: %v", name, err)
		}
	}

	if _, err := os.Stat(filepath.Join(parent, "escaped")); !os.IsNotExist(err) {
		t.Fatalf("archive wrote outside the installation: %v", err)
	}
}
