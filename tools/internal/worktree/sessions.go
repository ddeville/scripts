package worktree

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/session"
	"github.com/ddeville/scripts/tools/internal/session/bridge"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

func sessionName(item Info) string {
	return strings.NewReplacer(".", "_", ":", "_").Replace(item.Repo + "-" + item.Name)
}

// An interactive devbox shell looks up its workspaces through the pane.
// The picker's SSH command already has that lookup and calls findTerminals directly.
func (p *Removal) findSessions(ctx context.Context) error {
	if bridge.Configured() {
		prefixes, err := bridge.TerminalPrefixes(ctx, p.Worktree.Path)
		if err != nil {
			return fmt.Errorf("look up workspace: %w", err)
		}

		return p.findTerminals(ctx, prefixes)
	}

	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}

	for _, s := range sessions {
		if s.Remote == "" && s.Path == p.Worktree.Path {
			p.Sessions = append(p.Sessions, s)
		}
	}

	return nil
}

func (p *Removal) findTerminals(ctx context.Context, prefixes []string) error {
	ids, err := zmx.LocalTerminals(ctx, prefixes)
	if err != nil {
		return fmt.Errorf("find workspace terminals: %w", err)
	}

	p.Terminals = ids

	return nil
}

// MatchSession matches canonical checkout paths, preferring the usual session name.
func MatchSession(item Info, sessions []tmux.Session) tmux.Session {
	var match tmux.Session

	for _, candidate := range sessions {
		if item.Host != "" {
			w := remote.ParseWorkspace(candidate.Remote)
			if w.Host == item.Host && w.Path == item.Path && (match.ID == "" || w.Name == item.Name) {
				match = candidate
			}
		} else if candidate.Remote == "" && candidate.Path == item.Path {
			if match.ID == "" || candidate.Name == sessionName(item) {
				match = candidate
			}
		}
	}

	return match
}

// Open reuses a matching session or creates the usual repo/editor/Codex windows.
func Open(ctx context.Context, item Info) (string, error) {
	if item.Host != "" {
		w := remote.ParseWorkspace(item.Session.Remote)

		target, _, err := remote.Open(ctx, item.Host, item.Path, remote.Options{Name: w.Name, Resume: true})
		if err != nil {
			return "", fmt.Errorf("open %s: %w", item.Location(), err)
		}

		return target.ID, nil
	}

	return ensureSession(ctx, item, nil)
}

func ensureSession(ctx context.Context, item Info, create *CreateOptions) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if _, err := readCheckout(item.Path); err != nil {
		return "", fmt.Errorf("worktree is no longer available: %w", err)
	}

	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return "", fmt.Errorf("list sessions: %w", err)
	}

	if existing := MatchSession(item, sessions); existing.ID != "" {
		return existing.ID, nil
	}

	name := tmux.AvailableName(sessions, sessionName(item))

	options := session.Options{
		Name: name, Directory: item.Path, DisplayName: item.Name,
		CodexCommand: []string{"codex", "resume"}, ActiveWindow: "repo",
	}
	if create != nil {
		options.CodexCommand = session.CodexFork(item.Path, create.Fork, false)
		options.CodexDirectory = create.Directory
		options.ActiveWindow = "codex"
	}

	id, err := session.Create(ctx, options)
	if err != nil {
		return "", fmt.Errorf("set up session: %w", err)
	}

	return id, nil
}
