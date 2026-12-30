package agents

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	agentdata "github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/palette"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/ui/panel"
	"github.com/ddeville/scripts/tools/internal/tui"
)

func stateStyle(state string) (lipgloss.Style, string, string) {
	style := lipgloss.NewStyle().Foreground(palette.ForState(state))

	switch state {
	case "approval":
		return style, "Approve", "Waiting for approval. Open the agent to approve or reject."
	case "input":
		return style, "Reply", "Waiting for your answer. Open the agent to reply."
	case "question":
		return style, "Working · Reply", "The agent is still working and has a question. Open the agent to reply."
	case "error":
		return style, "Check error", "The agent reported an error. Open it to investigate."
	case "ready":
		return style, "Read result", "A completed result is waiting to be read."
	case "working":
		return style, "Working", "Working. Open the agent to follow progress or steer it."
	case "idle":
		return style, "Idle", "Idle. Open the agent to continue the conversation."
	default:
		return style, "Check status", "Status is unknown. Open the agent to check."
	}
}

// Summary describes agents that need attention.
func (m *Model) Summary() string {
	if m.data.Err != nil {
		if m.data.At.IsZero() {
			return tui.Red.Render("Agent status unavailable")
		}

		return tui.Red.Render("Status unavailable · showing last known data")
	}

	if m.data.At.IsZero() {
		return tui.Muted.Render("Loading agents…")
	}

	var parts []string

	for _, state := range []string{"approval", "input", "question", "error", "ready"} {
		if count := m.data.Counts[state]; count > 0 {
			style, label, _ := stateStyle(state)
			parts = append(parts, style.Render(fmt.Sprintf("%s %d", label, count)))
		}
	}

	if len(parts) == 0 {
		return tui.Muted.Render("Nothing needs your attention")
	}

	return "Needs you:  " + strings.Join(parts, tui.Muted.Render("  ·  "))
}

func (m *Model) detailContent(width int) string {
	index := slices.IndexFunc(m.data.Agents, func(a agentdata.Agent) bool { return a.ID == m.selected })
	if index < 0 {
		return tui.Muted.Render("No conversation selected")
	}

	a := m.data.Agents[index]

	style, _, hint := stateStyle(a.State)
	if len(a.Panes) > 1 {
		style = tui.Yellow
		hint = fmt.Sprintf("This thread is open in %d tmux panes. Close the extra Codex instance, then try again.", len(a.Panes))
	}

	lines := panel.DetailHeader(a.Title, location(a), style.Render(hint), "to open")

	if a.Error != nil {
		lines = append(lines, "", tui.Red.Render(tui.CleanText(*a.Error)))
	}

	entries := m.activity.Entries
	if len(entries) == 0 {
		entries = []entry{{"Prompt", a.Preview}}
	}

	if m.activity.Err != nil {
		lines = append(lines, "", tui.Red.Render(tui.CleanText(m.activity.Err.Error())))
	}

	for _, e := range entries {
		text := []rune(e.Text)
		if len(text) > 6000 {
			text = text[:6000]
		}

		body := strings.ReplaceAll(tui.CleanText(string(text)), "\t", "    ")
		if e.Label == "Error" {
			body = tui.Red.Render(body)
		}

		lines = append(lines, "", tui.Heading.Render(e.Label), body)
	}

	return ansi.Wrap(strings.Join(lines, "\n"), width, "")
}

type activity struct {
	ID         string
	generation uint64
	Entries    []entry
	Err        error
}

type entry struct{ Label, Text string }

func activityEntries(data agentdata.Details) []entry {
	var entries []entry
	if data.HistoryError != nil {
		entries = append(entries, entry{"Error", *data.HistoryError})
	}

	var turn struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data.LatestTurn, &turn) == nil && turn.Error != nil {
		entries = append(entries, entry{"Error", turn.Error.Message})
	}

	for _, raw := range data.RecentItems {
		var row struct {
			Item struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Command string `json:"command"`
				Server  string `json:"server"`
				Tool    string `json:"tool"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"item"`
		}
		if json.Unmarshal(raw, &row) != nil {
			continue
		}

		item := row.Item
		e := entry{}

		switch item.Type {
		case "agentMessage":
			e = entry{"Agent", item.Text}
		case "userMessage":
			e.Label = "Prompt"

			for _, part := range item.Content {
				if part.Type == "text" {
					e.Text += part.Text + "\n"
				}
			}
		case "commandExecution":
			e = entry{"Command", item.Command}
		case "mcpToolCall":
			e = entry{"Tool", item.Server + " / " + item.Tool}
		}

		if e.Text != "" {
			entries = append(entries, e)
		}

		if len(entries) >= 3 {
			break
		}
	}

	return entries
}

// View renders the agent list and selected conversation.
func (m *Model) View() string {
	empty := "No conversations match this status"
	if m.data.At.IsZero() {
		empty = "Loading agents…"
	}

	if m.data.Err != nil {
		empty = "Could not read agent status"
	}

	return m.Panel.View(fmt.Sprintf("Agents · %d", m.Panel.List.Len()), "Selected agent", empty)
}

// Message provides connection errors or the current app notice for the footer.
func (m *Model) Message(notice string) string {
	if m.data.Err != nil {
		return tui.Red.Render("Agent status unavailable: " + tui.SingleLine(m.data.Err.Error()))
	}

	if notice != "" {
		return tui.Muted.Render(tui.CleanLine(notice))
	}

	if warning := m.data.Connection.Error; warning != nil {
		return tui.Yellow.Render("Partial status · " + tui.SingleLine(*warning))
	}

	if m.data.Pending {
		return tui.Muted.Render("Loading more agents…")
	}

	return ""
}

// Toolbar renders status filters and their counts.
func (m *Model) Toolbar() string {
	tabs := make([]string, 0, len(filters))
	for i, label := range filters {
		label = fmt.Sprintf(" %s %d ", label, len(m.filtered(i)))

		style := tui.Muted
		if i == m.filter {
			style = tui.Yellow.Background(tui.SelectedBackground)
		}

		tabs = append(tabs, style.Render(label))
	}

	return strings.Join(tabs, " ")
}
