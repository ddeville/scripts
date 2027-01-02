// Package arch translates the architecture names used by Go and release assets.
package arch

import (
	"fmt"
	"os"
)

// Names holds the GOARCH and Linux uname -m spellings of a CPU architecture.
type Names struct {
	Go    string
	Linux string
}

// Supported lists the Linux targets for a complete tool lockfile.
func Supported() []Names {
	return []Names{
		{Go: "amd64", Linux: "x86_64"},
		{Go: "arm64", Linux: "aarch64"},
	}
}

// Parse accepts Go, uname and common release asset names.
func Parse(name string) (Names, error) {
	if name == "x64" {
		name = "amd64"
	}

	for _, a := range Supported() {
		if name == a.Go || name == a.Linux {
			return a, nil
		}
	}

	return Names{}, fmt.Errorf("%w: unsupported architecture %q", os.ErrInvalid, name)
}

// Pick selects an upstream-specific spelling or build variant.
func (a Names) Pick(amd64, arm64 string) string {
	if a.Go == "arm64" {
		return arm64
	}

	return amd64
}
