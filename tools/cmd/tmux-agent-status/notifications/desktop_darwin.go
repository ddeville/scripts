package notifications

import (
	"context"
	"crypto/rand"
	"os/exec"
	"time"
)

// macOS terminals need neither an X11 nor a Wayland display.
const desktopFilter = "1"

func show(ctx context.Context, title, body string) {
	group := "agent-" + rand.Text()

	send, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := exec.CommandContext(send, "terminal-notifier", "-group", group, // #nosec G204 -- Title and body are separate arguments.
		"-title", title, "-message", body).Run(); err != nil {
		return
	}

	<-ctx.Done()

	remove, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()

	_ = exec.CommandContext(remove, "terminal-notifier", "-remove", group).Run() // #nosec G204 -- Generated group identifier.
}
