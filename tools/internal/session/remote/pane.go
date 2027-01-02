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
	"os/signal"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/tui"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// AttachPane runs the initial program once and keeps the pane attached to
// that terminal across SSH disconnects.
func AttachPane(ctx context.Context, requested, reply string, program ...string) error {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer cancel()

	// Register before publishing the wrapper PID to the close bindings.
	closeRequests := make(chan os.Signal, 1)

	signal.Notify(closeRequests, syscall.SIGUSR1)
	defer signal.Stop(closeRequests)

	// A raw respawn may replay a command whose caller has already left.
	var conn net.Conn
	if reply != "" {
		conn, _ = (&net.Dialer{}).DialContext(ctx, "unix", reply)
	}

	p, err := currentPane(ctx, requested)
	if err != nil {
		if conn != nil {
			_, _ = io.WriteString(conn, err.Error())
			_ = conn.Close()
		}

		return err
	}

	// SSH may exit while the close request is still being verified.
	// Wait for both before reporting a successful close to tmux.
	var runErr error

	done := make(chan struct{})

	go func() {
		runErr = p.run(ctx, program, conn)

		close(done)
	}()

	for {
		select {
		case <-done:
			return runErr
		case <-closeRequests:
			if err := p.closeTerminal(ctx); err != nil {
				_ = tmux.Notify(ctx, "tm: "+tui.CleanLine(err.Error()))
				continue
			}

			cancel()
			<-done

			return nil
		}
	}
}

func (p pane) run(ctx context.Context, program []string, conn net.Conn) error {
	var startup paneStartup

	if conn != nil {
		if err := startup.receive(conn); err != nil {
			_ = conn.Close()
			return err
		}

		startup.ready = func() {
			_, _ = io.WriteString(conn, "+"+p.target.Terminal)
			_ = conn.Close()
			conn = nil
		}
	}

	err := p.start(ctx, program, startup)
	if conn != nil {
		if err != nil {
			_, _ = io.WriteString(conn, err.Error())
		}

		_ = conn.Close()
	} else if startup.ready == nil && err != nil && !errors.Is(err, errDisconnected) {
		_ = tmux.Notify(ctx, "tm: "+tui.CleanLine(err.Error()))
	}

	for errors.Is(err, errDisconnected) {
		err = p.reconnect(ctx)
	}

	return err
}

type pane struct {
	target       tmux.Attachment
	master       sshmux.Master
	dir, project string
}

func currentPane(ctx context.Context, requested string) (pane, error) {
	id := os.Getenv("TMUX_PANE")

	panes, err := tmux.Attachments(ctx, id)
	if err != nil {
		return pane{}, fmt.Errorf("find attachment: %w", err)
	}

	p, ok := panes[id]
	if !ok {
		return pane{}, fmt.Errorf("%w: expected a tmux pane", os.ErrInvalid)
	}

	var dir, project string

	if p.Terminal == "" {
		var w remoteSession
		if err := json.Unmarshal([]byte(os.Getenv(tmux.RemoteEnv)), &w); err != nil {
			return pane{}, fmt.Errorf("read remote workspace: %w", err)
		}

		project = displayName(path.Base(w.Path))

		p.Host, p.Connection, p.Terminal, p.Agent = w.Host, w.Connection, requested, w.Agent
		if slices.Contains(roles, requested) {
			dir = w.Path
			p.Terminal = zmx.NewID(w.prefix(), requested)
		} else if !strings.HasPrefix(p.Terminal, w.prefix()) {
			return pane{}, fmt.Errorf("%w: terminal belongs to another workspace", os.ErrInvalid)
		}
	}

	if zmx.Role(p.Terminal) == "" {
		return pane{}, fmt.Errorf("%w: invalid terminal ID", os.ErrInvalid)
	}

	master, err := sshmux.ForSession(p.Host, p.Connection)
	if err != nil {
		return pane{}, fmt.Errorf("find pane connection: %w", err)
	}

	return pane{target: p, master: master, dir: dir, project: project}, nil
}

func (p pane) start(ctx context.Context, program []string, startup paneStartup) error {
	if startup.ready == nil {
		// A split or a manual respawn owns its own management slot.
		m, err := p.inspect(ctx, p.target.Agent)
		if err != nil {
			return err
		}
		defer m.close()

		startup = m.startup
		startup.ready = func() {
			if _, err := m.verify(ctx, []string{p.target.Terminal}); err != nil {
				_ = tmux.Notify(ctx, "tm: "+tui.CleanLine(err.Error()))
			}

			m.close()
		}
	}

	// Record before launching. An ambiguous failure can only reattach here.
	if err := p.target.Record(ctx, p.project); err != nil {
		return fmt.Errorf("record remote pane: %w", err)
	}

	err := p.attach(ctx, zmx.Attach(p.target.Terminal, p.dir, program...), startup)
	if errors.Is(err, sshmux.ErrChannelRefused) && p.project != "" {
		_ = p.target.CloseOnExit(ctx)
	}

	return err
}

func (p pane) inspect(ctx context.Context, agent string) (*management, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)

	m, err := acquire(ctx, p.master)
	if err != nil {
		cancel()
		return nil, err
	}

	m.cancel = cancel
	if err := m.inspect(ctx, agent, ""); err != nil {
		m.close()
		return nil, fmt.Errorf("reserve management slot: %w", err)
	}

	return m, nil
}

var errDisconnected = errors.New("SSH disconnected")

func (p pane) attach(ctx context.Context, command string, startup paneStartup) error {
	sshCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	timer := time.AfterFunc(15*time.Second, cancel)
	defer timer.Stop()

	output := &paneOutput{opened: func() { timer.Stop(); startup.ready() }}

	command, closeBridge := startup.forwardBridge(sshCtx, p, command)
	defer closeBridge()

	code, err := p.master.RunInteractive(sshCtx, command, output)
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("attach pane: %w", ctx.Err())
	case errors.Is(err, sshmux.ErrChannelRefused):
		return fmt.Errorf("%w on %s (one MaxSessions slot is reserved for management)", err, p.target.Host)
	case code == 255:
		return errDisconnected
	case err != nil:
		return fmt.Errorf("SSH %s: %w", p.target.Host, err)
	default:
		return nil
	}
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
