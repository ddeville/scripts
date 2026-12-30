package notifications

import (
	"context"
	"crypto/rand"
	"os/exec"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

func show(ctx context.Context, server, title, body string) bool {
	binary, err := exec.LookPath("tmux")
	if err != nil {
		return false
	}

	// terminal-notifier runs -execute via a shell. Pass only a one-shot wakeup
	// to the original server. Thread data and navigation stay in the monitor.
	_, socket, _ := strings.Cut(server, "\t")
	token := "agent-" + rand.Text()
	wake := shell.Join(binary, "-N", "-S", socket, "wait-for", "-S", token)

	send, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := exec.CommandContext(send, "terminal-notifier", "-group", token, // #nosec G204 -- Only quoted tmux arguments enter the callback.
		"-title", title, "-message", body, "-execute", wake).Run(); err != nil {
		return false
	}

	_, err = tmux.RunOnSocket(ctx, socket, "-N", "wait-for", token)
	if err != nil {
		remove, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()

		_ = exec.CommandContext(remove, "terminal-notifier", "-remove", token).Run() // #nosec G204 -- Generated group token.

		return false
	}

	return ctx.Err() == nil
}

func activate(ctx context.Context, _ int) {
	_ = exec.CommandContext(ctx, "/usr/bin/open", "-b", "com.mitchellh.ghostty").Run()
}
