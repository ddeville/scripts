package notifications

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/tmux"
)

// Group by the picker colors in ui/agents/view.go. A working agent with
// a pending question appears only in yellow, just as it does in the list.
func renderStatus(counts map[string]int) string {
	var status strings.Builder

	add := func(color string, count int) {
		if count > 0 {
			fmt.Fprintf(&status, " #[fg=%s]● %d ", color, count)
		}
	}

	add("yellow", counts["approval"]+counts["input"]+counts["question"])
	add("red", counts["error"])
	add("green", counts["ready"])
	add("cyan", counts["working"])

	if status.Len() == 0 {
		return " #[fg=brightblack]● 0 #[default]"
	}

	status.WriteString("#[default]")

	return status.String()
}

type statusBar struct {
	server string
	last   *string
}

func (b *statusBar) set(ctx context.Context, status string) {
	if b.last != nil && *b.last == status {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// A replacement server can reuse the socket while the old monitor exits.
	pid, socket, _ := strings.Cut(b.server, "\t")

	_, err := tmux.RunOnSocket(ctx, socket, "-N", "if-shell", "-F", "#{==:#{pid},"+pid+"}",
		"set-option -g @agent_status '"+status+"'")
	if err == nil {
		b.last = &status
	}
}
