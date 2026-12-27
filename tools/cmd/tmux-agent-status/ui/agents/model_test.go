package agents_test

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	agentui "github.com/ddeville/scripts/tools/cmd/tmux-agent-status/ui/agents"
	"github.com/ddeville/scripts/tools/internal/tui"
)

func TestWorkingQuestionFilters(t *testing.T) {
	t.Parallel()

	m := agentui.New("", &tui.Tasks{})
	m.SetSize(100, 24)
	m.Update(t.Context(), agents.Snapshot{
		At: time.Now(), Counts: map[string]int{"question": 1},
		Agents: []agents.Agent{
			{ID: "idle", State: "idle"},
			{ID: "asking", State: "question", NeedsAttention: true},
		},
	})

	if got := m.Summary(); !strings.Contains(got, "Working · Reply 1") {
		t.Fatalf("summary = %q", got)
	}

	for _, filter := range []string{"Needs you", "Working"} {
		m.Update(t.Context(), tea.KeyPressMsg{Code: tea.KeyTab})

		if m.Panel.List.Len() != 1 || m.Panel.List.SelectedID() != "asking" {
			t.Fatalf("%s should show only the agent with a question", filter)
		}
	}
}

func TestOriginMissingFromCachedSnapshot(t *testing.T) {
	t.Parallel()

	rows := []agents.Agent{
		{ID: "first", Panes: []string{"%1"}},
		{ID: "second", Panes: []string{"%2"}},
		{ID: "origin", Panes: []string{"%3"}},
	}

	for _, tc := range []struct {
		name string
		move bool
		want string
	}{
		{"follow origin", false, "origin"},
		{"respect navigation", true, "second"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := agentui.New("%3", &tui.Tasks{})
			m.SetSize(100, 24)
			m.Update(t.Context(), agents.Snapshot{Agents: rows[:2]})

			if tc.move {
				m.Update(t.Context(), tea.KeyPressMsg{Code: 'j', Text: "j"})
			}

			m.Update(t.Context(), agents.Snapshot{Agents: rows})

			if got := m.Panel.List.SelectedID(); got != tc.want {
				t.Fatalf("selected %q, want %q", got, tc.want)
			}
		})
	}
}
