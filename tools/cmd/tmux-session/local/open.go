// Package local manages local tmux workspaces.
package local

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ddeville/scripts/tools/internal/session"
	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

func resolveDirectory(path string) (string, error) {
	directory, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve directory: %w", err)
	}

	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return "", fmt.Errorf("resolve directory: %w", err)
	}

	info, err := os.Stat(directory)
	if err != nil {
		return "", fmt.Errorf("read directory: %w", err)
	}

	if !info.IsDir() {
		return "", fmt.Errorf("%w: not a directory: %s", os.ErrInvalid, directory)
	}

	return directory, nil
}

// Open finds or creates a workspace and reports whether it was created.
func Open(ctx context.Context, path, name string, bare bool) (tmux.Session, bool, error) {
	directory, err := resolveDirectory(path)
	if err != nil {
		return tmux.Session{}, false, err
	}

	if name == "" {
		name = filepath.Base(directory)
	}

	openLock, err := lock.Open(ctx)
	if err != nil {
		return tmux.Session{}, false, fmt.Errorf("lock local workspace: %w", err)
	}
	defer func() { _ = openLock.Close() }()

	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return tmux.Session{}, false, fmt.Errorf("list sessions: %w", err)
	}

	workspace := fmt.Sprintf("%q %q", directory, name)
	for _, s := range sessions {
		if s.Remote == "" && s.Workspace == workspace {
			return s, false, nil
		}
	}

	for _, s := range sessions {
		if s.Remote == "" && s.Workspace == "" && s.Path == directory && s.Name == name {
			if err := tmux.SetOption(ctx, s.ID, tmux.WorkspaceOption, workspace); err != nil {
				return tmux.Session{}, false, fmt.Errorf("identify existing workspace: %w", err)
			}

			return s, false, nil
		}
	}

	displayName := tmux.AvailableName(sessions, name)

	id, err := session.Create(ctx, session.Options{
		Name: displayName, Directory: directory, Workspace: workspace, Bare: bare,
	})
	if err != nil {
		return tmux.Session{}, false, fmt.Errorf("create workspace: %w", err)
	}

	return tmux.Session{ID: id, Name: displayName, Path: directory}, true, nil
}
