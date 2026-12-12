package agents

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/codex"
	"github.com/ddeville/scripts/tools/internal/sessionlock"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

// The SSH destination identifies the daemon. Different workspaces on that
// destination have separate masters but share one set of loaded threads.
type source struct {
	host, connection string
}

// A '#' cannot occur in a managed SSH destination or a Codex thread UUID.
func agentID(host, thread string) string {
	if host == "" {
		return thread
	}

	return host + "#" + thread
}

func splitID(id string) (host, thread string) {
	if host, thread, ok := strings.Cut(id, "#"); ok {
		return host, thread
	}

	return "", id
}

func sources(panes []tmux.Pane) []source {
	var result []source

	seen := make(map[string]bool)

	for _, p := range panes {
		if !seen[p.Host] && panePrefix(p) != "" {
			result = append(result, source{host: p.Host, connection: p.Connection})
			seen[p.Host] = true
		}
	}

	if len(result) == 0 {
		return []source{{}}
	}

	return result
}

// Only an existing pane can supply an SSH destination and master. An ID
// supplied to 'status --detail' must never initiate a new login.
func detailSource(ctx context.Context, id string) (source, string, error) {
	host, thread := splitID(id)
	if host == "" {
		return source{}, id, nil
	}

	panes, err := tmux.ListPanes(ctx)
	if err != nil {
		return source{}, "", fmt.Errorf("locate remote conversation: %w", err)
	}

	for _, p := range panes {
		if p.Host == host {
			if prefix := panePrefix(p); prefix != "" && strings.HasPrefix(thread, prefix) {
				return source{host: p.Host, connection: p.Connection}, thread, nil
			}
		}
	}

	return source{}, "", ErrPaneMatch
}

func (s source) query(ctx context.Context, read func(*codex.Client) error) error {
	if s.host == "" {
		client, err := codex.Connect(ctx)
		if err != nil {
			return fmt.Errorf("open daemon: %w", err)
		}
		defer client.Close()

		return read(client)
	}

	// Bound the whole query, including lock contention, so pane management
	// and the other hosts' status updates can keep making progress.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	master, err := sshmux.ForSession(s.host, s.connection)
	if err != nil {
		return fmt.Errorf("find SSH master: %w", err)
	}

	lock, err := sessionlock.Connection(ctx, master)
	if err != nil {
		return fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = lock.Close() }()

	err = master.RunStream(ctx, "exec codex app-server proxy", func(stream net.Conn) error {
		client, err := codex.ConnectStream(ctx, stream)
		if err != nil {
			return fmt.Errorf("open daemon: %w", err)
		}
		defer client.Close()

		return read(client)
	})
	if err != nil {
		return fmt.Errorf("query Codex proxy: %w", err)
	}

	return nil
}
