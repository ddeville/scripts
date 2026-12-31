package devtools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Build opens a Linux executable compiled from the workstation's tools checkout.
// On Linux and macOS the file stays readable after cleanup until the caller closes it.
func Build(ctx context.Context, home, goarch, pkg string) (*os.File, error) {
	dir, err := os.MkdirTemp("", "devbox-bootstrap-*")
	if err != nil {
		return nil, fmt.Errorf("create build directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	path := filepath.Join(dir, "binary")
	cmd := exec.CommandContext(ctx, "go", "build", // #nosec G204 -- Checkout-relative package and private build directory.
		"-trimpath",
		"-buildvcs=false",
		"-ldflags=-s -w",
		"-o", path,
		pkg,
	)
	cmd.Dir = filepath.Join(home, "scripts", "tools")
	cmd.Env = append(cmd.Environ(), "GOOS=linux", "GOARCH="+goarch, "CGO_ENABLED=0", "GOPROXY=off")
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("build %s in %s: %w", pkg, cmd.Dir, err)
	}

	binary, err := os.Open(path) // #nosec G304 -- Built in our private directory.
	if err != nil {
		return nil, fmt.Errorf("open built %s: %w", pkg, err)
	}

	return binary, nil
}
