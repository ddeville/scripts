package agents

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ddeville/scripts/tools/internal/codex"
	"github.com/ddeville/scripts/tools/internal/codex/remote"
	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/shell"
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

// ThreadID is the identifier understood by Codex on the agent's host.
func (a Agent) ThreadID() string {
	_, thread := splitID(a.ID)

	return thread
}

func (s source) master() (sshmux.Master, error) {
	master, err := sshmux.ForSession(s.host, s.connection)
	if err != nil {
		return sshmux.Master{}, fmt.Errorf("find SSH master: %w", err)
	}

	return master, nil
}

// ConnectedHosts returns one existing connection per destination, including
// workspaces with no running conversation. It never starts an SSH connection.
func ConnectedHosts(ctx context.Context) (map[string]sshmux.Master, error) {
	panes, err := tmux.ListPanes(ctx, "", remote.HostOption)
	if err != nil {
		return nil, fmt.Errorf("scan remote panes: %w", err)
	}

	masters := make(map[string]sshmux.Master)

	for _, pane := range panes {
		s, ok := paneSource(pane)
		if !ok || s.host == "" || masters[s.host].ID != "" {
			continue
		}

		master, err := s.master()
		if err != nil {
			return nil, err
		}

		masters[s.host] = master
	}

	return masters, nil
}

// RemoteMaster rechecks the destination when submitting a worktree request.
func RemoteMaster(ctx context.Context, host string) (sshmux.Master, error) {
	masters, err := ConnectedHosts(ctx)
	if err != nil {
		return sshmux.Master{}, err
	}

	if master, ok := masters[host]; ok {
		return master, nil
	}

	return sshmux.Master{}, fmt.Errorf("%w: no active connection to %s", os.ErrNotExist, host)
}

func sources(panes []agentPane) map[source][]agentPane {
	result := make(map[source][]agentPane)
	masters := make(map[string]source)

	for _, p := range panes {
		s, ok := masters[p.source.host]
		if !ok {
			s = p.source
			masters[s.host] = s
		}

		result[s] = append(result[s], p)
	}

	return result
}

// query keeps a client only when the SSH master can still admit a management
// command. Hold the same lock as pane creation through that capacity check.
func (s source) query(ctx context.Context, probe bool, use func(*codex.Client, bool) error) error {
	if s.host == "" {
		client, err := codex.Connect(ctx)
		if err != nil {
			return fmt.Errorf("open daemon: %w", err)
		}
		defer client.Close()

		return use(client, true)
	}

	master, err := s.master()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	timer := time.AfterFunc(2*time.Second, cancel)
	defer timer.Stop()

	connLock, err := lock.Connection(ctx, master)
	if err != nil {
		return fmt.Errorf("lock SSH connection: %w", err)
	}

	release := sync.OnceFunc(func() { _ = connLock.Close() })
	defer release()

	command := shell.RemoteScript("exec codex app-server proxy")

	err = master.RunStream(ctx, command, func(stream net.Conn) error {
		client, err := codex.ConnectStream(ctx, stream)
		if err != nil {
			return fmt.Errorf("open daemon: %w", err)
		}
		defer client.Close()

		keep := probe && master.HasSpareSession(ctx)
		if keep {
			timer.Stop()
			release()
			// Bound SSH shutdown if the proxy stops consuming input.
			defer timer.Reset(time.Second)
		}

		return use(client, keep)
	})
	if err != nil {
		return fmt.Errorf("query Codex proxy: %w", err)
	}

	return nil
}
