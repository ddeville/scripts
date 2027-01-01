package remote

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// ClosePanes ends the remote terminals in a pane or window before closing local panes.
func ClosePanes(ctx context.Context, target string) error {
	panes, err := tmux.Attachments(ctx, target)
	if err != nil {
		return fmt.Errorf("find close target: %w", err)
	}

	var local []tmux.Attachment

	groups := make(map[sshmux.Master][]tmux.Attachment)

	for _, p := range panes {
		if p.ID != target && p.WindowID != target {
			continue
		}

		if p.Terminal != "" {
			if zmx.Role(p.Terminal) == "" {
				return fmt.Errorf("%w: invalid remote terminal ID", os.ErrInvalid)
			}

			master, err := sshmux.ForSession(p.Host, p.Connection)
			if err != nil {
				return fmt.Errorf("find pane connection: %w", err)
			}

			groups[master] = append(groups[master], p)
		}

		if p.Dead || p.Reconnecting || p.Terminal == "" {
			local = append(local, p)
		}
	}

	if len(groups) == 0 {
		return fmt.Errorf("%w: no remote terminal at %s", os.ErrInvalid, target)
	}

	for master, group := range groups {
		if err := stopTerminals(ctx, master, group); err != nil {
			return fmt.Errorf("could not confirm remote close on %s: %w", master.Host, err)
		}
	}

	for _, p := range local {
		if err := p.KillPane(ctx); err != nil {
			return fmt.Errorf("close pane %s: %w", p.ID, err)
		}
	}

	return nil
}

func stopTerminals(ctx context.Context, master sshmux.Master, panes []tmux.Attachment) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	m, err := acquire(ctx, master)
	if err != nil {
		return err
	}
	defer m.close()

	var live, dead []string

	for _, p := range panes {
		if p.Dead || p.Reconnecting {
			dead = append(dead, p.Terminal)
		} else {
			live = append(live, p.Terminal)
		}
	}

	if err := m.open(ctx, panes[0].Agent, zmx.Stop(live, dead)); err != nil {
		return err
	}

	list, err := m.channel.Read()
	if err != nil {
		return fmt.Errorf("stop terminals: %w", err)
	}

	if err := m.channel.Close(); err != nil {
		return fmt.Errorf("close channel: %w", err)
	}

	names, err := zmx.Parse(list)
	if err != nil {
		return fmt.Errorf("check closed terminals: %w", err)
	}

	for _, p := range panes {
		if names[p.Terminal] != zmx.Missing {
			return fmt.Errorf("%w: terminal %s is still running", os.ErrInvalid, p.ID)
		}
	}

	return nil
}
