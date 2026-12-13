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

// Parse accepts Go, uname and common release asset names.
func Parse(name string) (Names, error) {
	switch name {
	case "amd64", "x86_64", "x64":
		return Names{Go: "amd64", Linux: "x86_64"}, nil
	case "arm64", "aarch64":
		return Names{Go: "arm64", Linux: "aarch64"}, nil
	default:
		return Names{}, fmt.Errorf("%w: unsupported architecture %q", os.ErrInvalid, name)
	}
}

// Pick selects an upstream-specific spelling or build variant.
func (a Names) Pick(amd64, arm64 string) string {
	if a.Go == "arm64" {
		return arm64
	}

	return amd64
}
