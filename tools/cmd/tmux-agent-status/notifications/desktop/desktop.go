// Package desktop delivers and withdraws native alerts for agent state changes.
package desktop

import (
	"context"
	"slices"
	"strings"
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

// Start returns a function for applying successive snapshots and one for
// withdrawing outstanding alerts at shutdown. Pass nil to disable alerts.
func Start(ctx context.Context, server string) (update func([]agents.Agent), stop func()) {
	var (
		workers sync.WaitGroup
		seen    history
	)

	start := func(ctx context.Context, a agents.Agent) {
		workers.Go(func() { notify(ctx, server, a) })
	}

	update = func(current []agents.Agent) {
		seen = seen.update(ctx, current, start)
	}

	stop = func() {
		update(nil)
		workers.Wait()
	}

	return update, stop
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

func notify(ctx context.Context, server string, a agents.Agent) {
	if !shouldNotify(ctx, server, a.Panes[0]) {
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
	show(ctx, title, messages[a.State]+" · pane "+a.Panes[0])
}

func shouldNotify(ctx context.Context, server, pane string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// I/e reads each client's own environment, even when SSH and desktop
	// clients share a session. No client needs to be selected for delivery.
	const local = "#{?#{I/e:SSH_CONNECTION},0,#{?#{I/e:SSH_TTY},0," + desktopFilter + "}}"

	_, socket, _ := strings.Cut(server, "\t")

	lines, err := tmux.RunOnSocket(ctx, socket, "-N", "list-clients", "-f", local, "-F", "#{pane_id}\t#{client_flags}")
	if err != nil {
		return false
	}

	return needsAttention(lines, pane)
}

func needsAttention(lines, pane string) bool {
	attached := false

	for line := range strings.Lines(lines) {
		current, raw, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")

		flags := strings.Split(raw, ",")
		if slices.Contains(flags, "control-mode") || slices.Contains(flags, "read-only") {
			continue
		}

		if current == pane && slices.Contains(flags, "focused") {
			return false
		}

		attached = true
	}

	return attached
}
