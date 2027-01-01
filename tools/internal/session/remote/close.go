package remote

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ddeville/scripts/tools/internal/zmx"
)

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

	if err := m.open(ctx, agent, zmx.Stop(p.target.Terminal)); err != nil {
		return err
	}

	list, err := m.channel.Read()
	if err != nil {
		return fmt.Errorf("stop terminal: %w", err)
	}

	if err := m.channel.Close(); err != nil {
		return fmt.Errorf("close channel: %w", err)
	}

	names, err := zmx.Parse(list)
	if err != nil {
		return fmt.Errorf("check closed terminal: %w", err)
	}

	if names[p.target.Terminal] != zmx.Missing {
		return fmt.Errorf("%w: terminal %s is still running", os.ErrInvalid, p.target.ID)
	}

	return nil
}
