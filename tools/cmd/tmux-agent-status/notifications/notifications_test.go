//nolint:testpackage // Exercise transitions and client selection without touching the desktop.
package notifications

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
		t.Fatal("resolved and disconnected agents retained clickable alerts")
	}

	local.State = "idle"
	update(remote, local) // Reconnecting should not repeat the approval.
	remote.State = "error"
	update(remote, local)

	want := []string{"thread question", "box#thread approval", "thread input", "box#thread error"}
	if !slices.Equal(sent, want) {
		t.Fatalf("alerts = %v, want %v", sent, want)
	}
}

func TestAmbiguousPaneRetiresClick(t *testing.T) {
	t.Parallel()

	var (
		seen   history
		clicks []context.Context
	)

	update := func(state string, panes ...string) {
		a := agents.Agent{ID: "thread", State: state, Panes: panes}
		seen = seen.update(t.Context(), []agents.Agent{a}, func(ctx context.Context, _ agents.Agent) {
			clicks = append(clicks, ctx)
		})
	}

	update("working", "%1")
	update("question", "%1")
	update("question", "%1", "%2")
	update("question", "%2")

	if len(clicks) != 1 || clicks[0].Err() == nil {
		t.Fatal("an ambiguous target must cancel the click without replaying it on another pane")
	}
}

func TestChooseDesktopClient(t *testing.T) {
	t.Parallel()

	const (
		other = "ssh\t42\t%1\tattached,focused\t99\n" +
			"observer\t11\t%2\tattached,focused,read-only\t98\n" +
			"control\t11\t%3\tattached,control-mode\t97\n"
		local = "recent\t11\t%4\tattached\t12\nolder\t11\t%5\tattached\t11\n"
		focus = "focused\t12\t%6\tattached,focused,UTF-8\t10\n"
	)

	// 11 and 12 are attached through shells. The GUI application behind
	// 12 was itself launched from another terminal. 42 has no GUI ancestor.
	apps := applications{
		parents: map[int]int{11: 20, 20: 100, 12: 21, 21: 200, 200: 100, 42: 22, 22: 1},
		count:   map[int]int{100: 1, 200: 1},
	}
	pick := func(lines string) client {
		return chooseClient(lines, apps.owner)
	}

	if got := pick(other); got.name != "" {
		t.Fatalf("selected an ineligible client: %+v", got)
	}

	if got := pick(other + local); got.name != "recent" || got.focused || got.pid != 100 {
		t.Fatalf("without focus, wanted the most recently active desktop client, got %+v", got)
	}

	for _, lines := range []string{other + local + focus, focus + local + other} {
		if got := pick(lines); got.name != "focused" || got.pane != "%6" || !got.focused || got.pid != 200 {
			t.Fatalf("expected the focused desktop client and its terminal, got %+v", got)
		}
	}
}
