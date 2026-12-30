// Package notifications delivers desktop alerts and the tmux status indicator.
package notifications

import (
	"context"
	"sync"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/config"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/notifications/desktop"
)

// Start follows the shared monitor. Configuration changes reuse its latest
// snapshot so switching outputs doesn't restart agents or replay desktop alerts.
func Start(ctx context.Context, monitor *agents.Monitor, server string) (configure func(config.Notifications), stop func()) {
	ctx, cancel := context.WithCancel(ctx)

	var (
		mu       sync.Mutex
		settings config.Notifications
		current  agents.Snapshot
	)

	updateDesktop, stopDesktop := desktop.Start(ctx, server)
	bar := statusBar{server: server}

	// Called under mu by the monitor loop and config reloads.
	apply := func() {
		targets, status := outputs(settings, current)
		updateDesktop(targets)
		bar.set(ctx, status)
	}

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
			current = data

			apply()
			mu.Unlock()
		}
	}()

	configure = func(next config.Notifications) {
		mu.Lock()
		defer mu.Unlock()

		if ctx.Err() != nil {
			return
		}

		settings = next

		apply()
	}

	stop = func() {
		mu.Lock()
		cancel()
		mu.Unlock()

		<-done
		stopDesktop()
		bar.set(context.WithoutCancel(ctx), "")
	}

	return configure, stop
}

func outputs(settings config.Notifications, data agents.Snapshot) (targets []agents.Agent, status string) {
	if settings.Mode == "desktop" || settings.Mode == "both" {
		targets = data.Agents
	}

	if settings.Mode == "tmux" || settings.Mode == "both" {
		status = renderStatus(data.Counts)
	}

	return targets, status
}
