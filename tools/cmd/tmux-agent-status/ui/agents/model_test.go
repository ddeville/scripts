package agents_test

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	agentui "github.com/ddeville/scripts/tools/cmd/tmux-agent-status/ui/agents"
	"github.com/ddeville/scripts/tools/internal/tui"
)

func TestWorkingQuestionFilters(t *testing.T) {
	t.Parallel()

	m := agentui.New("", &tui.Tasks{})
	m.SetSize(100, 24)
	m.Update(t.Context(), agents.Snapshot{Agents: []agents.Agent{
		{ID: "asking", State: "question", NeedsAttention: true},
		{ID: "blocked", State: "input", NeedsAttention: true},
		{ID: "busy", State: "working"},
	}})

	for _, want := range [][]string{{"asking", "blocked"}, {"asking", "busy"}} {
		m.Update(t.Context(), tea.KeyPressMsg{Code: tea.KeyTab})

		got := make([]string, m.Panel.List.Len())
		for i := range got {
			row, _ := m.Panel.List.Item(i)
			got[i] = row.ID
		}

		if !slices.Equal(got, want) {
			t.Fatalf("filtered agents = %v, want %v", got, want)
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
