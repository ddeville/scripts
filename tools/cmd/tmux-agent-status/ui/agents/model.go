// Package agents manages the Agents section and its conversation previews.
package agents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	agentdata "github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/daemon"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/ui/panel"
	"github.com/ddeville/scripts/tools/internal/tui"
)

// Model owns agent snapshots, filtering, selection, and activity requests.
type Model struct {
	Panel                                           panel.Model
	tasks                                           *tui.Tasks
	data                                            agentdata.Snapshot
	selected, initialPane, originPane, originThread string
	filter                                          int
	activity                                        activity
	activityGeneration                              uint64
	activityCancel                                  context.CancelFunc
}

type tickMsg struct{}

// New starts the section with the originating pane as its initial selection.
func New(pane string, tasks *tui.Tasks) Model {
	return Model{Panel: panel.New(), initialPane: pane, originPane: pane, tasks: tasks}
}

// Snapshot returns the last known agent data and connection state.
func (m *Model) Snapshot() agentdata.Snapshot { return m.data }

// OriginID returns the conversation found in the originating tmux pane.
func (m *Model) OriginID() string { return m.originThread }

// Init requests the next snapshot from the shared monitor.
func (m *Model) Init(ctx context.Context) tea.Cmd {
	after := m.data.At

	return m.tasks.Track(func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()

		return daemon.Snapshot(ctx, after, true)
	})
}

func tick() tea.Cmd { return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} }) }

// Update handles section input and applies status and activity results.
func (m *Model) Update(ctx context.Context, message tea.Msg) tea.Cmd {
	switch msg := message.(type) {
	case agentdata.Snapshot:
		if msg.Err != nil {
			m.data.Err = msg.Err
			if errors.Is(msg.Err, daemon.ErrVersionChanged) {
				return nil
			}

			return tick()
		}

		for _, a := range msg.Agents {
			if m.originThread == "" && slices.Contains(a.Panes, m.originPane) {
				m.originThread = a.ID
			}
		}

		m.data = msg

		cmd := m.updateAgents(ctx)
		if cmd == nil && m.selected != "" && m.activityCancel == nil {
			cmd = m.refreshActivity(ctx)
		}

		return tea.Batch(m.Init(ctx), cmd)
	case tickMsg:
		return m.Init(ctx)
	case activity:
		if msg.ID == m.selected && msg.generation == m.activityGeneration {
			m.activity = msg
			m.activityCancel = nil
			m.updateAgentDetails()
		}
	case tea.KeyPressMsg:
		m.initialPane = ""

		if key.Matches(msg, Keys.NextFilter, Keys.PreviousFilter, Keys.Attention) {
			return m.changeFilter(ctx, msg)
		}

		cmd := m.Panel.Update(msg)
		selected := m.selectAgent(ctx, m.Panel.List.SelectedID())
		m.updateAgentDetails()

		return tea.Batch(cmd, selected)
	}

	return nil
}

// SetSize updates the shared panels and rewraps the selected conversation.
func (m *Model) SetSize(width, rows int) {
	m.Panel.SetSize(width, rows)
	m.updateAgentDetails()
}

func (m *Model) changeFilter(ctx context.Context, msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, Keys.Attention):
		if m.filter == filterAttention {
			m.filter = filterAll
		} else {
			m.filter = filterAttention
		}
	case key.Matches(msg, Keys.PreviousFilter):
		m.filter = (m.filter + len(filters) - 1) % len(filters)
	default:
		m.filter = (m.filter + 1) % len(filters)
	}

	return m.updateAgents(ctx)
}

const (
	filterAll = iota
	filterAttention
	filterWorking
	filterUnread
	filterIdle
)

var filters = []string{"All", "Needs you", "Working", "Unread", "Idle"}

func (m *Model) refreshActivity(ctx context.Context) tea.Cmd {
	if m.activityCancel != nil {
		m.activityCancel()
		m.activityCancel = nil
	}

	m.activityGeneration++
	if m.selected == "" {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	m.activityCancel = cancel
	id, generation := m.selected, m.activityGeneration

	return m.tasks.Track(func() tea.Msg {
		defer cancel()

		data, err := daemon.ReadDetails(ctx, id)

		return activity{ID: id, generation: generation, Entries: activityEntries(data), Err: err}
	})
}

func (m *Model) filtered(filter int) []agentdata.Agent {
	var result []agentdata.Agent

	for _, a := range m.data.Agents {
		match := false

		switch filter {
		case filterAll:
			match = true
		case filterAttention:
			match = a.NeedsAttention
		case filterWorking:
			match = a.State == "working"
		case filterUnread:
			match = a.State == "ready"
		case filterIdle:
			match = a.State == "idle"
		}

		if match {
			result = append(result, a)
		}
	}

	return result
}

func (m *Model) selectAgent(ctx context.Context, id string) tea.Cmd {
	if m.selected == id {
		return nil
	}

	m.selected = id
	m.Panel.Details.GotoTop()
	m.activity = activity{ID: id}
	m.updateAgentDetails()

	return m.refreshActivity(ctx)
}

func (m *Model) updateAgents(ctx context.Context) tea.Cmd {
	filtered := m.filtered(m.filter)
	slices.SortStableFunc(filtered, func(a, b agentdata.Agent) int { return cmp.Compare(a.SessionNumber, b.SessionNumber) })

	items := make([]tui.ListItem, 0, len(filtered))
	for _, a := range filtered {
		items = append(items, Row(a))
	}

	selected := m.selected
	if m.initialPane != "" {
		for _, a := range filtered {
			if slices.Contains(a.Panes, m.initialPane) {
				selected = a.ID
				m.initialPane = ""

				break
			}
		}

		if !m.data.Pending {
			m.initialPane = ""
		}
	}

	m.Panel.List.SetItems(items, selected)
	cmd := m.selectAgent(ctx, m.Panel.List.SelectedID())
	m.updateAgentDetails()

	return cmd
}

func (m *Model) updateAgentDetails() {
	m.Panel.Details.SetContent(m.detailContent(m.Panel.Details.Width()))
}

func location(a agentdata.Agent) string {
	path := cmp.Or(a.Cwd, "Unknown location")
	if a.Host != "" {
		return tui.CleanLine(a.Host + " · " + path)
	}

	return tui.ShortPath(path)
}

// Row renders a conversation consistently in the list and fork chooser.
func Row(a agentdata.Agent) tui.ListItem {
	style, label, _ := stateStyle(a.State)
	if len(a.Panes) > 1 {
		label += fmt.Sprintf(" · %d panes", len(a.Panes))
	}

	indicator := "●"
	if a.State == "idle" {
		indicator = "○"
	}

	title := a.Title
	if a.ParentID != nil {
		title = "↳ " + title
	}

	return tui.ListItem{ID: a.ID, Group: location(a), Title: title, Subtitle: a.Preview, Status: label, Indicator: indicator, StatusStyle: style}
}
