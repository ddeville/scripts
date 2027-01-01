package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/tui"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// Reconnect runs on pane-died. A dropped master can interrupt many panes at
// once. Elect one recovery job under the session lock, and release it under
// that same lock so a new failure during the last attempt is never missed.
func Reconnect(ctx context.Context, host, id string) error {
	master, err := sshmux.ForSession(host, id)
	if err != nil {
		return fmt.Errorf("find session connection: %w", err)
	}

	return reconnect(ctx, master)
}

func reconnect(ctx context.Context, master sshmux.Master) error {
	m, err := acquire(ctx, master)
	if err != nil {
		return err
	}
	defer func() {
		if m != nil {
			m.close()
		}
	}()

	job, err := os.OpenFile(master.Socket+".retry", os.O_RDWR|os.O_CREATE, 0o600) // #nosec G304 -- Private SSH socket directory.
	if err != nil {
		return fmt.Errorf("open recovery lock: %w", err)
	}
	defer func() { _ = job.Close() }()

	if err := syscall.Flock(int(job.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}

		return fmt.Errorf("lock recovery: %w", err)
	}

	for delay := time.Second; ; delay = min(delay*2, 30*time.Second) {
		err := m.recoverPanes(ctx)
		if err == nil || errors.Is(err, sshmux.ErrSignIn) {
			_ = os.Remove(job.Name()) // Job locks are opened only while the session lock is held.
			return nil
		}

		m.close()

		if delay == 4*time.Second {
			_ = tmux.Notify(ctx, "tm: retrying recovery for "+master.Host+" · "+tui.CleanLine(err.Error()))
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}

		m, err = acquire(ctx, master)
		if err != nil {
			return err
		}
	}
}

func (m *management) recoverPanes(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	defer m.closeChannel()

	panes, err := tmux.Attachments(ctx, "")
	if err != nil {
		return fmt.Errorf("inspect interrupted panes: %w", err)
	}

	s := remoteSession{Host: m.master.Host, Connection: m.master.ID}

	var first tmux.Attachment

	for _, p := range panes {
		if s.interrupted(p) {
			first = p
			break
		}
	}

	if first.ID == "" {
		return nil
	}

	connectErr := m.inspect(ctx, first.Agent, "")
	if connectErr != nil && !errors.Is(connectErr, sshmux.ErrSignIn) {
		return fmt.Errorf("restore connection: %w", connectErr)
	}

	// Another pane may have moved or lost its connection during the login.
	panes, err = tmux.Attachments(ctx, "")
	if err != nil {
		return fmt.Errorf("inspect interrupted panes: %w", err)
	}

	if connectErr != nil {
		for _, p := range panes {
			if s.interrupted(p) {
				_ = p.RequireSignIn(ctx)
			}
		}

		return connectErr
	}

	plan, err := s.plan(panes, m.inventory, reconnectOnly)
	if err != nil {
		return err
	}

	for _, p := range plan.ended {
		if err := p.MarkEnded(ctx); err != nil {
			return fmt.Errorf("mark ended pane: %w", err)
		}
	}

	// The hook runs tmux-remote-pane by absolute path. The tmux server's
	// PATH can differ from the workstation shell that opened the session.
	helper, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate tmux-remote-pane: %w", err)
	}

	if _, err := m.startPanes(ctx, nil, plan.start, helper); err != nil {
		return err
	}

	if len(plan.deferred) > 0 {
		return fmt.Errorf("%w: zmx terminals unreachable: %s", os.ErrDeadlineExceeded, strings.Join(plan.deferred, ", "))
	}

	return nil
}

func (s remoteSession) interrupted(p tmux.Attachment) bool {
	return p.Host == s.Host && p.Connection == s.Connection && p.Dead && p.ExitStatus == "255" &&
		!p.NeedsSignIn && !p.Ended && zmx.Role(p.Terminal) != ""
}
