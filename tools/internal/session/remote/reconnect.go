package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tui"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

var errEnded = errors.New("remote terminal ended")

// Each pane recovers only its own terminal. No connection lock is held
// during backoff, so siblings, explicit opens and closes can make progress.
func (p pane) reconnect(ctx context.Context) error {
	agent, err := p.target.BeginReconnect(ctx)
	if err != nil {
		return fmt.Errorf("mark pane disconnected: %w", err)
	}

	var (
		delay   time.Duration
		failure string
	)

	for ctx.Err() == nil {
		restore, err := muteInput()
		if err != nil {
			return err
		}

		// Keep the latest failure visible without filling scrollback overnight.
		_, _ = fmt.Fprintf(os.Stdout, "\033[?1049l\033[0m\033[?25h\033[H\033[JDisconnected from %s · Reconnecting…\r\n%s\r\n", p.target.Host, failure)

		m, err := p.waitForTerminal(ctx, agent, delay)
		if restoreErr := restore(); restoreErr != nil {
			if m != nil {
				m.close()
			}

			return restoreErr
		}

		switch {
		case errors.Is(err, errEnded):
			_ = p.target.MarkEnded(ctx)
			return err
		case err == nil:
			opened := false
			startup := m.startup
			startup.ready = func() {
				opened = true

				m.close()

				_ = p.target.EndReconnect(ctx)
			}

			err = p.attach(ctx, zmx.Attach(p.target.Terminal, ""), startup)

			m.close()

			if opened || err == nil {
				return err
			}
		}

		failure = tui.CleanLine(err.Error())
		delay = min(max(time.Second, 2*delay), 30*time.Second)
	}

	return fmt.Errorf("reconnect pane: %w", ctx.Err())
}

func (p pane) waitForTerminal(ctx context.Context, agent string, delay time.Duration) (*management, error) {
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for reconnect: %w", ctx.Err())
	case <-time.After(delay):
	}

	m, err := p.inspect(ctx, agent)
	if errors.Is(err, sshmux.ErrSignIn) {
		// Keep input muted and accept closes until tm replaces this wrapper.
		_, _ = fmt.Fprintf(os.Stdout, "\033[H\033[JCheck SSH and rerun tm.\r\n%s\r\n", tui.CleanLine(err.Error()))

		if markErr := p.target.RequireSignIn(ctx); markErr != nil {
			return nil, fmt.Errorf("mark sign-in required: %w", markErr)
		}

		<-ctx.Done()
	}

	if err != nil {
		return nil, err
	}

	switch m.inventory[p.target.Terminal] {
	case zmx.Missing:
		m.close()
		return nil, errEnded
	case zmx.Unreachable:
		m.close()
		return nil, fmt.Errorf("%w: terminal unreachable", os.ErrDeadlineExceeded)
	case zmx.Attached, zmx.Detached:
		_, _ = fmt.Fprint(os.Stdout, "\033[2J\033[HAttaching…\r\n")
	}

	return m, nil
}
