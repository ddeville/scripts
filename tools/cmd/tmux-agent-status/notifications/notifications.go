// Package notifications delivers desktop alerts from the shared monitor.
package notifications

import (
	"context"
	"sync"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/config"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/notifications/desktop"
)

// Start follows the shared monitor. Re-enabling alerts uses the latest
// snapshot as a baseline so existing requests don't trigger notifications.
func Start(ctx context.Context, monitor *agents.Monitor, server string) (configure func(config.Notifications), stop func()) {
	ctx, cancel := context.WithCancel(ctx)

	var (
		mu      sync.Mutex
		enabled bool
		current []agents.Agent
	)

	updateDesktop, stopDesktop := desktop.Start(ctx, server)

	done := make(chan struct{})
	go func() {
		defer close(done)

		var after time.Time
		for {
			data, err := monitor.Next(ctx, after, true)
			if err != nil {
				return
			}

			after = data.At

			mu.Lock()

			current = data.Agents
			if enabled {
				updateDesktop(current)
			}

			mu.Unlock()
		}
	}()

	configure = func(next config.Notifications) {
		mu.Lock()
		defer mu.Unlock()

		if ctx.Err() != nil {
			return
		}

		enabled = next.Mode == "desktop"
		if enabled {
			updateDesktop(current)
		} else {
			updateDesktop(nil)
		}
	}

	stop = func() {
		mu.Lock()
		cancel()
		mu.Unlock()

		<-done
		stopDesktop()
	}

	return configure, stop
}
