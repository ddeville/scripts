//nolint:testpackage // Test mode selection without a running tmux server.
package notifications

import (
	"strings"
	"testing"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/config"
)

func TestNotificationModes(t *testing.T) {
	t.Parallel()

	// Idle agents still establish a baseline for future desktop alerts.
	data := agents.Snapshot{Agents: []agents.Agent{{State: "idle"}}, Counts: map[string]int{"idle": 1}}

	for _, tc := range []struct {
		mode         string
		desktop, bar bool
	}{
		{"desktop", true, false},
		{"both", true, true},
		{"tmux", false, true},
		{"off", false, false},
	} {
		targets, status := outputs(config.Notifications{Mode: tc.mode}, data)
		if (len(targets) > 0) != tc.desktop || (status != "") != tc.bar {
			t.Errorf("%s: unexpected desktop targets %v or status %q", tc.mode, targets, status)
		}

		if tc.bar && (strings.Count(status, "●") != 1 || !strings.Contains(status, "#[fg=brightblack]● 0")) {
			t.Errorf("%s: expected one muted zero, got %q", tc.mode, status)
		}
	}
}

func TestStatusGroupsByPickerColor(t *testing.T) {
	t.Parallel()

	status := renderStatus(map[string]int{
		"approval": 1, "input": 2, "question": 3, "error": 1, "ready": 2,
		"working": 4, "idle": 12, "unknown": 1, "attention": 9,
	})

	const want = "#[fg=yellow]● 6  #[fg=red]● 1  #[fg=green]● 2  #[fg=cyan]● 4 #[default]"
	if strings.TrimSpace(status) != want {
		t.Errorf("unexpected groups %q, want %q", status, want)
	}

	status = renderStatus(map[string]int{"working": 2, "idle": 10})
	if strings.TrimSpace(status) != "#[fg=cyan]● 2 #[default]" {
		t.Errorf("only working agents should be visible, got %q", status)
	}
}
