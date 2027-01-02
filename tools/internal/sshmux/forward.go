package sshmux

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ForwardSocket listens on the host and connects back to a workstation socket.
// The forward belongs to the master, so its owner must cancel it on detach.
func (d Master) ForwardSocket(ctx context.Context, remote, local string) (cancel func(), err error) {
	// Both sides must parse as Unix paths, never TCP addresses or extra fields.
	if !filepath.IsAbs(local) || !filepath.IsAbs(remote) || strings.ContainsAny(remote+local, `:\`) {
		return nil, fmt.Errorf("%w: invalid socket paths", os.ErrInvalid)
	}

	control := func(ctx context.Context, action string) error {
		ctx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()

		// Ignore configured forwards. ClearAllForwardings would also drop our -R.
		cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-S", d.Socket, // #nosec G204 -- Pinned master and Unix paths only.
			"-O", action, "-R", remote+":"+local, "--", d.Host)

		return cmd.Run()
	}

	if err := control(ctx, "forward"); err != nil {
		return nil, fmt.Errorf("forward socket: %w", err)
	}

	return func() { _ = control(context.WithoutCancel(ctx), "cancel") }, nil
}
