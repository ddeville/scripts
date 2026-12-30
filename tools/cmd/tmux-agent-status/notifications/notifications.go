// Package notifications delivers desktop alerts from the shared monitor.
package notifications

import (
	"context"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/notifications/desktop"
)

// Start follows one shared monitor. Stop withdraws outstanding alerts.
func Start(ctx context.Context, monitor *agents.Monitor, server string) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)

		update, stopDesktop := desktop.Start(ctx, server)
		defer stopDesktop()

		var after time.Time
		for {
			data, err := monitor.Next(ctx, after, true)
			if err != nil {
				return
			}

			after = data.At
			update(data.Agents)
		}
	}()

	return func() {
		cancel()
		<-done
	}
}
