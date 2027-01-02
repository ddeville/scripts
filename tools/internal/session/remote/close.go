package remote

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// WorkspaceTerminals finds the managed terminals for a checkout, including
// detached zmx sessions and panes moved into other local tmux sessions.
// The caller holds the master's management slot through the removal check.
func WorkspaceTerminals(ctx context.Context, master sshmux.Master, dir string) ([]tmux.Session, []string, error) {
	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list sessions: %w", err)
	}

	panes, err := tmux.Attachments(ctx, "")
	if err != nil {
		return nil, nil, fmt.Errorf("find workspace panes: %w", err)
	}

	list, err := master.Output(ctx, zmx.List())
	if err != nil {
		return nil, nil, fmt.Errorf("list remote terminals: %w", err)
	}

	inventory, err := zmx.Parse(string(list))
	if err != nil {
		return nil, nil, fmt.Errorf("read remote inventory: %w", err)
	}

	return removalTargets(master.Host, dir, sessions, panes, inventory)
}

func removalTargets(host, dir string, sessions []tmux.Session, panes map[string]tmux.Attachment, inventory zmx.Inventory) ([]tmux.Session, []string, error) {
	// The default workspace can outlive its local session. Named workspaces
	// are identifiable while tmux still holds their metadata.
	workspace := Workspace{Host: host, Path: dir, Name: path.Base(dir)}
	prefixes := []string{workspace.prefix()}

	for _, session := range sessions {
		if w := ParseWorkspace(session.Remote); w.Host == host && w.Path == dir && w.Name != workspace.Name {
			prefixes = append(prefixes, w.prefix())
		}
	}

	owns := func(id string) bool {
		return zmx.Role(id) != "" && slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(id, prefix) })
	}

	terminals := make(map[string]bool)

	for id, state := range inventory {
		if !owns(id) {
			continue
		}

		if state == zmx.Unreachable {
			return nil, nil, fmt.Errorf("%w: unreachable terminal %s", os.ErrDeadlineExceeded, id)
		}

		terminals[id] = true
	}

	affected := make(map[string]bool)

	for _, pane := range panes {
		if pane.Host == host && owns(pane.Terminal) {
			terminals[pane.Terminal] = true
			affected[pane.SessionID] = true
		}
	}

	var targets []tmux.Session

	for _, s := range sessions {
		if affected[s.ID] {
			targets = append(targets, s)
		}
	}

	return targets, slices.Sorted(maps.Keys(terminals)), nil
}

// CloseTerminals stops only the reviewed zmx IDs. Never kill an entire local
// session, which can also contain unrelated panes.
func CloseTerminals(ctx context.Context, master sshmux.Master, ids []string) error {
	if len(ids) == 0 {
		return nil
	}

	if err := stopTerminals(ctx, master, ids...); err != nil {
		return err
	}

	panes, err := tmux.Attachments(ctx, "")
	if err != nil {
		return fmt.Errorf("find remaining panes: %w", err)
	}

	for _, pane := range panes {
		if pane.Host == master.Host && slices.Contains(ids, pane.Terminal) {
			if err := pane.KillPane(ctx); err != nil {
				return fmt.Errorf("close pane %s: %w", pane.ID, err)
			}
		}
	}

	return nil
}

// Only an explicit close may end the remote terminal. Keep the wrapper
// running until zmx confirms the terminal is gone, even during reconnect.
func (p pane) closeTerminal(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	m, err := acquire(ctx, p.master)
	if err != nil {
		return err
	}
	defer m.close()

	agent, err := p.target.CurrentAgent(ctx)
	if err != nil {
		return fmt.Errorf("read agent for close: %w", err)
	}

	if err := p.master.Connect(ctx, agent); err != nil {
		return fmt.Errorf("SSH: %w", err)
	}

	return stopTerminals(ctx, p.master, p.target.Terminal)
}

func stopTerminals(ctx context.Context, master sshmux.Master, ids ...string) error {
	list, err := master.Output(ctx, zmx.Stop(ids...))
	if err != nil {
		return fmt.Errorf("stop terminals: %w", err)
	}

	names, err := zmx.Parse(string(list))
	if err != nil {
		return fmt.Errorf("check closed terminal: %w", err)
	}

	for _, id := range ids {
		if names[id] != zmx.Missing {
			return fmt.Errorf("%w: terminal %s is still running", os.ErrInvalid, id)
		}
	}

	return nil
}
