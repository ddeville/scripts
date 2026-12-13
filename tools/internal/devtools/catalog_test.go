//nolint:testpackage // Check the exact release asset names used by the downloader.
package devtools

import (
	"errors"
	"os"
	"testing"
)

func catalogTool(t *testing.T, target, name string) Tool {
	t.Helper()

	tools, err := Catalog(target)
	if err != nil {
		t.Fatal(err)
	}

	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}

	t.Fatalf("missing %s in catalog", name)

	return Tool{}
}

func TestCatalogArchitectures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		target, tool, tag, want string
	}{
		{"x86_64", "jq", "jq-1.8", "jq-linux-amd64"},
		{"amd64", "eza", "v0.23", "eza_x86_64-unknown-linux-musl.tar.gz"},
		{"arm64", "eza", "v0.23", "eza_aarch64-unknown-linux-gnu.tar.gz"},
		{"x64", "tmux", "v3.8a", "tmux-3.8a-linux-x86_64.tar.gz"},
		{"aarch64", "tmux", "v3.8a", "tmux-3.8a-linux-arm64.tar.gz"},
		{"arm64", "fd", "v10.5", "fd-v10.5-aarch64-unknown-linux-musl.tar.gz"},
	} {
		if got := catalogTool(t, tc.target, tc.tool).asset(tc.tag); got != tc.want {
			t.Errorf("%s on %s: got %q, want %q", tc.tool, tc.target, got, tc.want)
		}
	}

	if _, err := Catalog("riscv64"); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("unsupported architecture: %v", err)
	}
}
