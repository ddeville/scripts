package devtools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Build compiles a Linux executable from the workstation's tools checkout.
func Build(ctx context.Context, home, goarch, pkg string) ([]byte, error) {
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

	data, err := os.ReadFile(path) // #nosec G304 -- Built in our private directory.
	if err != nil {
		return nil, fmt.Errorf("read built %s: %w", pkg, err)
	}

	return data, nil
}
