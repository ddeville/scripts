// Package daemon shares a local agent monitor between clients of one tmux server.
package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

func connect(ctx context.Context) (net.Conn, error) {
	server, err := tmux.ServerID(ctx)
	if err != nil {
		return nil, fmt.Errorf("find tmux: %w", err)
	}

	dir, err := sshmux.CacheDir()
	if err != nil {
		return nil, fmt.Errorf("find status directory: %w", err)
	}

	sum := sha256.Sum256([]byte(server))
	path := filepath.Join(dir, fmt.Sprintf("agents-%x", sum[:10]))
	dial := func() (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("connect to status daemon: %w", err)
		}

		return conn, nil
	}

	if conn, err := dial(); conn != nil || err != nil {
		return conn, err
	}

	startupLock, err := lock.AgentStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock status startup: %w", err)
	}
	defer func() { _ = startupLock.Close() }()

	if conn, err := dial(); conn != nil || err != nil {
		return conn, err
	}

	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale status socket: %w", err)
		}
	}

	if err := start(ctx, path, server); err != nil {
		return nil, err
	}

	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("contact new status daemon: %w", err)
	}

	return conn, nil
}

// Bind before exec so simultaneous clients can connect immediately, including
// while the child is still starting. Only the child unlinks the socket.
func start(ctx context.Context, path, server string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate status executable: %w", err)
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fmt.Errorf("listen for agent clients: %w", err)
	}
	defer func() { _ = listener.Close() }()

	file, err := listener.File()
	if err != nil {
		return fmt.Errorf("share listener: %w", err)
	}
	defer func() { _ = file.Close() }()

	cmd := exec.CommandContext(context.WithoutCancel(ctx), exe, "serve", server) // #nosec G204 -- Detached copy of this binary with the tmux server identity.
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{file}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start agent monitor: %w", err)
	}

	listener.SetUnlinkOnClose(false)

	go func() { _ = cmd.Wait() }()

	return nil
}
