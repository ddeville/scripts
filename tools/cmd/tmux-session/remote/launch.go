package remote

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-session/sessionlock"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// Give sshd the real requests in order, with the management slot occupied.
func (m *management) startPanes(ctx context.Context, target *tmux.Session, windows []window) (bool, error) {
	if len(windows) == 0 {
		return false, nil
	}

	helper, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("locate tmux-session: %w", err)
	}

	ids := make([]string, 0, len(windows))
	for i, win := range windows {
		reply := filepath.Join(filepath.Dir(m.master.Socket), "open-"+rand.Text()[:16])
		if err = win.start(ctx, target, helper, reply); err != nil {
			var skipped []string
			for _, pending := range windows[i:] {
				skipped = append(skipped, cmp.Or(pending.pane.ID, pending.role))
			}

			err = fmt.Errorf("could not open %s: %w", strings.Join(skipped, ", "), err)

			break
		}

		ids = append(ids, win.terminal)
	}

	if len(ids) == 0 {
		return false, err
	}

	current, checkErr := m.verify(ctx, ids)
	if target != nil {
		for i, id := range ids {
			if windows[i].inSession(target.ID) && current[id] == zmx.Attached {
				return true, errors.Join(err, checkErr)
			}
		}
	}

	return false, errors.Join(err, checkErr)
}

// tmux returns as soon as it forks the helper. Read its one-time startup
// result before proceeding or releasing the management session.
func (w *window) start(ctx context.Context, target *tmux.Session, helper, reply string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: reply})
	if err != nil {
		return fmt.Errorf("listen for pane startup: %w", err)
	}

	defer func() { _ = listener.Close() }()

	command := []string{helper, "--remote-pane", cmp.Or(w.terminal, w.role), "--pane-reply", reply}
	switch {
	case w.pane.ID != "":
		err = w.pane.Resume(ctx, command...)
	case target.ID == "":
		err = createRemote(ctx, target, w.role, command...)
	default:
		err = tmux.StartWindow(ctx, target.ID, w.role, "", command...)
	}

	if err != nil {
		return fmt.Errorf("start %s: %w", w.role, err)
	}

	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()

	conn, err := listener.Accept()
	if err != nil {
		return fmt.Errorf("wait for %s: %w", w.role, err)
	}
	defer func() { _ = conn.Close() }()

	stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	result, err := io.ReadAll(io.LimitReader(conn, 16<<10))
	if err != nil {
		return fmt.Errorf("read pane startup: %w", err)
	}

	switch {
	case len(result) == 0:
		return fmt.Errorf("pane startup: %w", io.ErrUnexpectedEOF)
	case result[0] == '+' && zmx.Role(string(result[1:])) != "":
		w.terminal = string(result[1:])
		return nil
	default:
		return errors.New(string(result)) //nolint:err113 // The pane sends its startup error.
	}
}

func createRemote(ctx context.Context, target *tmux.Session, role string, command ...string) error {
	// Only allocating a session name and starting tmux require the local lock.
	lock, err := sessionlock.Open(ctx)
	if err != nil {
		return fmt.Errorf("lock session creation: %w", err)
	}
	defer func() { _ = lock.Close() }()

	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}

	target.Name = tmux.AvailableName(sessions, target.Name)

	defaultCommand := "exec " + shell.Join(command[0], "--remote-pane", "shell")

	target.ID, err = tmux.NewRemoteSession(ctx, *target, role, defaultCommand, command...)
	if err != nil {
		return fmt.Errorf("create remote session: %w", err)
	}

	return nil
}
