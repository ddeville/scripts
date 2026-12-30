package notifications

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/palette"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

func renderStatus(counts map[string]int) string {
	var status strings.Builder

	for _, group := range palette.Active {
		count := 0
		for _, state := range group.States {
			count += counts[state]
		}

		if count > 0 {
			fmt.Fprintf(&status, " #[fg=colour%d]● %d ", group.Color, count)
		}
	}

	if status.Len() == 0 {
		fmt.Fprintf(&status, " #[fg=colour%d]● 0 ", palette.Muted)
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
