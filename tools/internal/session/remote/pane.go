package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/tui"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// AttachPane serves one pane, returning its SSH exit status for the pane-died hook.
func AttachPane(ctx context.Context, requested, reply string, program ...string) (int, error) {
	var (
		ready func(string)
		conn  net.Conn
	)

	// A raw respawn may replay a command whose caller has already left.
	if reply != "" {
		conn, _ = (&net.Dialer{}).DialContext(ctx, "unix", reply)
		if conn != nil {
			defer func() { _ = conn.Close() }()

			ready = func(id string) {
				_, _ = io.WriteString(conn, "+"+id)
				_ = conn.Close()
			}
		}
	}

	status, err := runPane(ctx, requested, program, ready)
	if err != nil {
		if conn != nil {
			_, _ = io.WriteString(conn, err.Error())
		} else {
			_ = tmux.Notify(ctx, "tm: "+tui.CleanLine(err.Error()))
		}
	}

	return status, err
}

func runPane(ctx context.Context, requested string, program []string, ready func(string)) (int, error) {
	// Keep local setup failures retryable when reattaching an existing terminal.
	failure := 1
	if zmx.Role(requested) != "" {
		failure = 255
	}

	id := os.Getenv("TMUX_PANE")

	panes, err := tmux.Attachments(ctx, id)
	if err != nil {
		return failure, fmt.Errorf("find attachment: %w", err)
	}

	p, ok := panes[id]
	if !ok {
		return failure, fmt.Errorf("%w: expected a tmux pane", os.ErrInvalid)
	}

	var w remoteSession

	dir := ""

	if p.Terminal == "" {
		if err := json.Unmarshal([]byte(os.Getenv(tmux.RemoteEnv)), &w); err != nil {
			return failure, fmt.Errorf("read remote workspace: %w", err)
		}

		p.Host, p.Connection, p.Terminal, p.Agent = w.Host, w.Connection, requested, w.Agent
		if slices.Contains(roles, requested) {
			dir = w.Path
			p.Terminal = zmx.NewID(w.prefix(), requested)
		} else if !strings.HasPrefix(p.Terminal, w.prefix()) {
			return failure, fmt.Errorf("%w: terminal belongs to another workspace", os.ErrInvalid)
		}
	}

	if zmx.Role(p.Terminal) == "" {
		return failure, fmt.Errorf("%w: invalid terminal ID", os.ErrInvalid)
	}

	master, err := sshmux.ForSession(p.Host, p.Connection)
	if err != nil {
		return failure, fmt.Errorf("find pane connection: %w", err)
	}

	sshCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	timer := time.AfterFunc(15*time.Second, cancel)
	defer timer.Stop()

	// A split or a manual respawn owns its own management slot.
	if ready == nil {
		m, err := acquire(sshCtx, master)
		if err != nil {
			return failure, err
		}
		defer m.close()

		if err := m.inspect(sshCtx, p.Agent, ""); err != nil {
			return failure, fmt.Errorf("reserve management slot: %w", err)
		}

		ready = func(id string) {
			if _, err := m.verify(sshCtx, []string{id}); err != nil {
				_ = tmux.Notify(ctx, "tm: "+tui.CleanLine(err.Error()))
			}

			m.close()
		}
	}

	var project, reconnect string

	if panes[id].Terminal == "" {
		helper, err := os.Executable()
		if err != nil {
			return failure, fmt.Errorf("locate tmux-remote-pane: %w", err)
		}

		project = displayName(path.Base(w.Path))
		reconnect = "exec " + shell.Join(helper, "reconnect", master.Host, master.ID)
	}

	// Record before launching. An ambiguous failure can only reattach here.
	if err := p.Record(sshCtx, project, reconnect); err != nil {
		return failure, fmt.Errorf("record remote pane: %w", err)
	}

	output := &paneOutput{opened: func() { ready(p.Terminal); timer.Stop() }}

	code, err := master.RunInteractive(sshCtx, zmx.Attach(p.Terminal, dir, program...), output)
	if code < 0 {
		return failure, fmt.Errorf("SSH %s: %w", p.Host, err)
	}

	if err == nil || output.opened == nil {
		return code, nil
	}

	if errors.Is(err, sshmux.ErrChannelRefused) {
		if panes[id].Terminal == "" {
			_ = p.CloseOnExit(ctx)
		}

		return code, fmt.Errorf("%w on %s (one MaxSessions slot is reserved for management)", sshmux.ErrChannelRefused, p.Host)
	}

	if failure == 255 {
		code = 255
	}

	return code, fmt.Errorf("SSH %s: %w", p.Host, err)
}

type paneOutput struct{ opened func() }

func (w *paneOutput) Write(data []byte) (int, error) {
	if w.opened != nil && bytes.IndexByte(data, 0) >= 0 {
		w.opened()
		w.opened = nil
	}

	n, err := os.Stdout.Write(data)
	if err != nil {
		return n, fmt.Errorf("write terminal output: %w", err)
	}

	return n, nil
}
