//nolint:testpackage // Exercise transitions and focus suppression without touching the desktop.
package desktop

import (
	"context"
	"slices"
	"testing"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
)

func TestAlertLifetime(t *testing.T) {
	t.Parallel()

	local := agents.Agent{ID: "thread", Panes: []string{"%1"}, State: "approval"}
	remote := agents.Agent{ID: "box#thread", Panes: []string{"%2"}, State: "input"}

	var (
		seen history
		sent []string
	)

	canceled := make(map[string]func() bool)

	update := func(current ...agents.Agent) {
		seen = seen.update(t.Context(), current, func(ctx context.Context, a agents.Agent) {
			sent = append(sent, a.ID+" "+a.State)
			canceled[a.ID] = func() bool { return ctx.Err() != nil }
		})
	}

	update(local)
	update(local, remote) // The remote host connected later.
	local.State, remote.State = "working", "working"
	update(local, remote)
	local.State, remote.State = "question", "approval"
	update(local, remote)
	update(remote, local)

	question, approval := canceled[local.ID], canceled[remote.ID]
	if question == nil || approval == nil || question() || approval() {
		t.Fatalf("expected two independent pending alerts, got %v", sent)
	}

	local.State = "input"
	update(local, remote)

	if !question() || approval() {
		t.Fatal("changing the local question should withdraw only its old alert")
	}

	local.State = "ready"
	update(local)

	if !canceled[local.ID]() || !approval() {
		t.Fatal("resolved and disconnected agents retained alerts")
	}

	local.State = "idle"
	update(remote, local) // Reconnecting should not repeat the approval.
	remote.State = "error"
	update(remote, local)

	update() // Disabling desktop alerts clears the current snapshot.

	if !canceled[remote.ID]() {
		t.Fatal("disabling desktop alerts should withdraw the pending error")
	}

	update(remote, local) // Re-enabling must not replay the error.

	want := []string{"thread question", "box#thread approval", "thread input", "box#thread error"}
	if !slices.Equal(sent, want) {
		t.Fatalf("alerts = %v, want %v", sent, want)
	}
}

func TestAmbiguousPaneWithdrawsAlert(t *testing.T) {
	t.Parallel()

	var (
		seen   history
		alerts []context.Context
	)

	update := func(state string, panes ...string) {
		a := agents.Agent{ID: "thread", State: state, Panes: panes}
		seen = seen.update(t.Context(), []agents.Agent{a}, func(ctx context.Context, _ agents.Agent) {
			alerts = append(alerts, ctx)
		})
	}

	update("working", "%1")
	update("question", "%1")
	update("question", "%1", "%2")
	update("question", "%2")

	if len(alerts) != 1 || alerts[0].Err() == nil {
		t.Fatal("an ambiguous pane must withdraw the alert without replaying it on another pane")
	}
}

func TestFocusSuppression(t *testing.T) {
	t.Parallel()

	const (
		observers = "%1\tattached,focused,read-only\n%1\tattached,control-mode\n"
		other     = "%2\tattached,focused\n"
		unfocused = "%1\tattached,UTF-8\n"
		focused   = "%1\tattached,focused,UTF-8\n"
	)

	if needsAttention(observers, "%1") {
		t.Fatal("observers alone should not trigger desktop alerts")
	}

	if !needsAttention(observers+other+unfocused, "%1") {
		t.Fatal("only a focused interactive client on the agent pane should suppress the alert")
	}

	if needsAttention(other+focused, "%1") || needsAttention(focused+other, "%1") {
		t.Fatal("a focused agent pane should suppress the alert regardless of client order")
	}
}
