package remote

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// One operation owns the management slot from inventory through pane admission.
// The connection lock also serializes starting a replacement master.
type management struct {
	master    sshmux.Master
	lock      *os.File
	cancel    context.CancelFunc
	channel   *sshmux.Control
	dir       string
	startup   paneStartup
	inventory zmx.Inventory
}

func acquire(ctx context.Context, master sshmux.Master) (*management, error) {
	connLock, err := lock.Connection(ctx, master)
	if err != nil {
		return nil, fmt.Errorf("lock SSH connection: %w", err)
	}

	return &management{master: master, lock: connLock}, nil
}

func (m *management) close() {
	if m.lock == nil {
		return
	}

	if m.channel != nil {
		_ = m.channel.Close()
	}

	if m.cancel != nil {
		m.cancel()
	}

	_ = m.lock.Close()
	m.lock = nil
}

func (m *management) open(ctx context.Context, agent, command string) error {
	if err := m.master.Connect(ctx, agent); err != nil {
		return fmt.Errorf("SSH: %w", err)
	}

	channel, err := m.master.OpenControl(ctx, command)
	if err != nil {
		return fmt.Errorf("open management channel: %w", err)
	}

	m.channel = channel

	return nil
}

func (m *management) inspect(ctx context.Context, agent, request string) error {
	if err := m.openWithBridge(ctx, agent, zmx.Inspect(request)); err != nil {
		return err
	}

	dir, err := m.channel.Read()
	if err != nil {
		return fmt.Errorf("resolve remote directory: %w", err)
	}

	list, err := m.channel.Read()
	if err != nil {
		return fmt.Errorf("list remote terminals: %w", err)
	}

	m.dir = dir

	m.inventory, err = zmx.Parse(list)
	if err != nil {
		return fmt.Errorf("parse inventory: %w", err)
	}

	return nil
}

// SSH admitting a channel doesn't guarantee zmx started. Check the actual
// client counts for the whole batch before releasing the reserved slot.
func (m *management) verify(ctx context.Context, ids []string) (zmx.Inventory, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var (
		current zmx.Inventory
		missing []string
	)

	for {
		list, err := m.channel.Next(ctx)
		if err != nil {
			if ctx.Err() != nil && len(missing) != 0 {
				break
			}

			return nil, fmt.Errorf("check terminal startup: %w", err)
		}

		current, err = zmx.Parse(list)
		if err != nil {
			return nil, fmt.Errorf("check terminal startup: %w", err)
		}

		missing = missing[:0]

		for _, id := range ids {
			if current[id] != zmx.Attached {
				missing = append(missing, zmx.Role(id))
			}
		}

		if len(missing) == 0 {
			return current, nil
		}

		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
			continue
		}

		break
	}

	return current, fmt.Errorf("%w: zmx did not attach %s", ctx.Err(), strings.Join(missing, ", "))
}
