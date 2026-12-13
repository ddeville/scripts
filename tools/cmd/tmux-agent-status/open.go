package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/daemon"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

var errThreadGone = errors.New("thread is no longer running in tmux")

func openThread(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	client, err := tmux.SingleClient(ctx)
	if err != nil {
		return fmt.Errorf("open agent: %w", err)
	}

	data := daemon.Snapshot(ctx, time.Time{}, false)
	if data.Err != nil {
		return data.Err
	}

	if !slices.ContainsFunc(data.Agents, func(a agents.Agent) bool { return a.ID == id }) {
		return errThreadGone
	}

	pane, err := data.ResolvePane(ctx, id)
	if err != nil {
		return fmt.Errorf("open agent: %w", err)
	}

	if err := tmux.SwitchPane(ctx, pane, client); err != nil {
		return fmt.Errorf("open agent: %w", err)
	}

	return nil
}
