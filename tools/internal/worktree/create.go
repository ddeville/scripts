package worktree

import (
	"context"
	"fmt"

	"github.com/ddeville/scripts/tools/internal/session"
)

// Create makes a managed checkout and records its session in Info.Session
// unless NoTmux is set. The checkout survives a session setup failure.
func Create(ctx context.Context, root string, options CreateOptions) (Info, error) {
	if !options.NoTmux {
		if err := session.CheckTools(); err != nil {
			return Info{}, fmt.Errorf("check session tools: %w", err)
		}
	}

	item, err := createWorktree(ctx, root, options)
	if err != nil {
		return item, fmt.Errorf("create worktree: %w", err)
	}

	if options.NoTmux {
		return item, nil
	}

	id, err := ensureSession(ctx, item, &options)

	return sessionResult(item, id, err)
}

func sessionResult(item Info, id string, err error) (Info, error) {
	if err != nil {
		return item, fmt.Errorf("worktree created at %s, but session setup failed: %w", item.Location(), err)
	}

	item.Session.ID = id

	return item, nil
}
