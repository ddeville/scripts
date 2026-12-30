package notifications_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/config"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/notifications"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

func TestStatusReload(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("requires tmux")
	}

	socket := filepath.Join(t.TempDir(), "tmux.sock")
	run := func(args ...string) string {
		t.Helper()

		out, err := tmux.RunOnSocket(t.Context(), socket, args...)
		if err != nil {
			t.Fatal(err)
		}

		return strings.TrimSpace(out)
	}

	server := run("-f", "/dev/null", "new-session", "-dP", "-F", "#{pid}\t#{socket_path}", "sleep", "30")
	defer run("kill-server")

	// No monitor updates: reloading alone must publish and clear the indicator.
	configure, stop := notifications.Start(t.Context(), agents.NewMonitor(), server)
	defer stop()

	configure(config.Notifications{Mode: "tmux"})

	if got := run("show-options", "-gqv", "@agent_status"); !strings.Contains(got, "● 0") {
		t.Fatalf("missing idle indicator after enabling tmux: %q", got)
	}

	configure(config.Notifications{Mode: "off"})

	if got := run("show-options", "-gqv", "@agent_status"); got != "" {
		t.Fatalf("stale indicator after disabling notifications: %q", got)
	}
}
