package notifications

import (
	"context"
	"crypto/rand"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

const desktopFilter = "1"

func selectClient(ctx context.Context, lines string) client {
	// AppKit knows which processes represent interactive applications, including
	// terminals embedded in editors. No Accessibility or System Events access.
	const list = `
ObjC.import('AppKit')
const apps = $.NSWorkspace.sharedWorkspace.runningApplications
const result = []
for (let i = 0; i < apps.count; i++) {
    const app = apps.objectAtIndex(i)
    if (app.activationPolicy === $.NSApplicationActivationPolicyRegular)
        result.push({ pid: app.processIdentifier })
}
JSON.stringify(result)`

	apps, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", list).Output()
	if err != nil {
		return client{}
	}

	return chooseClient(lines, desktopApps(apps).owner)
}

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

func activate(ctx context.Context, pid int) {
	const focus = `
ObjC.import('AppKit')
function run(argv) {
    const app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(Number(argv[0]))
    app.activateWithOptions(0)
}`

	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", focus, strconv.Itoa(pid)).Run() // #nosec G204 -- A numeric PID is passed separately from the fixed script.
}
