// Package lock serializes tmux workspace creation, SSH management, and agent status startup.
package lock

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
)

// Open serializes name allocation, including the first tmux server startup.
func Open(ctx context.Context) (*os.File, error) {
	return acquire(ctx, "open.lock")
}

// AgentStatus serializes stale socket cleanup and status daemon startup.
func AgentStatus(ctx context.Context) (*os.File, error) {
	return acquire(ctx, "agent-status.lock")
}

// Host covers concurrent lookups that might resolve to the same remote path.
func Host(ctx context.Context, host string) (*os.File, error) {
	sum := sha256.Sum256([]byte(host))
	return acquire(ctx, fmt.Sprintf("open-%x.lock", sum[:10]))
}

// Connection protects the single management slot shared by tm and agent queries.
func Connection(ctx context.Context, master sshmux.Master) (*os.File, error) {
	return lockFile(ctx, master.Socket+".lock")
}

func acquire(ctx context.Context, name string) (*os.File, error) {
	dir, err := sshmux.CacheDir()
	if err != nil {
		return nil, fmt.Errorf("locate tmux session cache: %w", err)
	}

	return lockFile(ctx, filepath.Join(dir, name))
}

func lockFile(ctx context.Context, filename string) (*os.File, error) {
	lock, err := os.OpenFile(filename, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- Internal lock file in a private directory.
	if err != nil {
		return nil, fmt.Errorf("open session lock: %w", err)
	}

	for ctx.Err() == nil {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}

		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = lock.Close()
			return nil, fmt.Errorf("acquire session lock: %w", err)
		}

		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}

	_ = lock.Close()

	return nil, fmt.Errorf("wait for session lock: %w", ctx.Err())
}
