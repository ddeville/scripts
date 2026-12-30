// Package notifications delivers clickable desktop alerts from the shared monitor.
package notifications

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

var messages = map[string]string{
	"approval": "Approval requested",
	"input":    "Waiting for your input",
	"question": "Question pending",
	"error":    "Agent error",
}

type observation struct {
	state  string
	pane   string
	cancel context.CancelFunc
}

type history map[string]observation

// Start follows one shared monitor. Stop withdraws alerts and reaps any
// pending click listeners before the daemon exits or is replaced.
func Start(ctx context.Context, monitor *agents.Monitor, server string) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)

	var workers sync.WaitGroup

	start := func(ctx context.Context, a agents.Agent) {
		workers.Go(func() { notify(ctx, monitor, server, a) })
	}

	workers.Go(func() {
		var (
			after time.Time
			seen  history
		)

		for {
			data, err := monitor.Next(ctx, after, true)
			if err != nil {
				return
			}

			after = data.At
			seen = seen.update(ctx, data.Agents, start)
		}
	})

	return func() {
		cancel()
		workers.Wait()
	}
}

func (prev history) update(ctx context.Context, current []agents.Agent, start func(context.Context, agents.Agent)) history {
	next := make(history, len(current))
	for _, a := range current {
		if len(a.Panes) != 1 {
			continue
		}

		old, known := prev[a.ID]
		if known && old.state == a.State && old.pane == a.Panes[0] {
			next[a.ID] = old
			delete(prev, a.ID)

			continue
		}

		// Baseline each thread separately. Remote hosts can load late or reconnect.
		entry := observation{state: a.State, pane: a.Panes[0]}
		if known && old.state != a.State && messages[a.State] != "" {
			child, cancel := context.WithCancel(ctx)
			entry.cancel = cancel

			start(child, a)
		}

		next[a.ID] = entry
	}

	for _, old := range prev {
		if old.cancel != nil {
			old.cancel()
		}
	}

	return next
}

func notify(ctx context.Context, monitor *agents.Monitor, server string, a agents.Agent) {
	client := desktopClient(ctx, server)
	if client.name == "" || client.focused && client.pane == a.Panes[0] {
		return
	}

	// Titles can contain the user's prompt. Only expose the project and host.
	title := "Codex"
	if a.Project != "" {
		title += " · " + a.Project
	}

	if a.Host != "" {
		title += " (" + a.Host + ")"
	}

	// Dunst stacks identical notifications, including ones for different threads.
	if !show(ctx, server, title, messages[a.State]+" · pane "+a.Panes[0]) {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	data, err := monitor.Next(ctx, time.Time{}, true)
	if err != nil || !slices.ContainsFunc(data.Agents, func(current agents.Agent) bool {
		return current.ID == a.ID && current.State == a.State && slices.Equal(current.Panes, a.Panes)
	}) {
		return
	}

	client = desktopClient(ctx, server)
	if client.name == "" {
		return
	}

	pane, err := data.ResolvePane(ctx, a.ID)
	if err == nil && pane == a.Panes[0] && tmux.SwitchPane(ctx, pane, client.name) == nil {
		activate(ctx, client.pid)
	}
}
