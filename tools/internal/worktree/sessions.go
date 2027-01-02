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

type sessionOptions struct {
	Fork       string
	ForkPicker bool
	SourceDir  string
}

func sessionName(item Info) string {
	return strings.NewReplacer(".", "_", ":", "_").Replace(item.Repo + "-" + item.Name)
}

func workspaceTerminals(ctx context.Context, path string) (zmx.Terminals, error) {
	client, err := bridge.Dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("contact workstation: %w", err)
	}
	defer func() { _ = client.Close() }()

	reply, err := client.LookupWorkspace(ctx, &bridge.LookupWorkspaceRequest{Path: path})
	if err != nil {
		return nil, fmt.Errorf("look up workspace: %w", err)
	}

	ids, err := zmx.LocalTerminals(ctx, reply.GetTerminalPrefixes())
	if err != nil {
		return nil, fmt.Errorf("find workspace terminals: %w", err)
	}

	return ids, nil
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

	return ensureSession(ctx, item, sessionOptions{})
}

func ensureSession(ctx context.Context, item Info, options sessionOptions) (string, error) {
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

	command := []string{"codex", "resume"}
	window := "repo"

	if options.Fork != "" || options.ForkPicker {
		command = session.CodexFork(item.Path, options.Fork, false)
		window = "codex"
	}

	id, err := session.Create(ctx, session.Options{
		Name: name, Directory: item.Path, DisplayName: item.Name,
		CodexDirectory: options.SourceDir, CodexCommand: command, ActiveWindow: window,
	})
	if err != nil {
		return "", fmt.Errorf("set up session: %w", err)
	}

	return id, nil
}
