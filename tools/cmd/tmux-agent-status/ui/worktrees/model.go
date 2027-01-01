// Package worktrees manages the Worktrees section and its create/remove forms.
package worktrees

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/ui/panel"
	"github.com/ddeville/scripts/tools/internal/git"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/tui"
	"github.com/ddeville/scripts/tools/internal/worktree"
)

// Model owns worktree discovery, Git status, sessions, and management forms.
type Model struct {
	Panel                  panel.Model
	tasks                  *tui.Tasks
	root, source           string
	width, rows            int
	byHost                 map[string][]worktree.Info // The empty host is local.
	treeGeneration         uint64
	nextStatus             int
	pendingHosts           int
	preferred              string
	navigated              bool
	sessionsReady, loading bool
	treeError, notice      string
	data                   agents.Snapshot
	originThread           string
	create                 *createForm
	remove                 *removeForm
	planVersion            uint64
	operationCancel        context.CancelFunc
}

// OpenSessionMsg asks the app to close the popup and switch to a created session.
type OpenSessionMsg struct{ ID string }

// New discovers worktrees before asynchronous status collection begins.
func New(root, source string, tasks *tui.Tasks) Model {
	m := Model{Panel: panel.New(), tasks: tasks, root: root, source: source}

	items, err := worktree.Discover(root)
	if err != nil {
		m.treeError = err.Error()
	}

	m.byHost = map[string][]worktree.Info{"": items}
	m.updateTreeList("")

	if w := remote.ParseWorkspace(os.Getenv(tmux.RemoteEnv)); w.Host != "" {
		m.preferred = worktree.Info{Host: w.Host, Path: w.Path}.Location()
	}

	for _, item := range items {
		if source == item.Path || strings.HasPrefix(source, item.Path+string(filepath.Separator)) {
			m.Panel.List.SelectID(item.Path)
			break
		}
	}

	return m
}

// Init starts discovery on the first visit to the Worktrees area.
func (m *Model) Init(ctx context.Context) tea.Cmd {
	if m.treeGeneration != 0 {
		return nil
	}

	return m.loadTreeStatus(ctx)
}

// Busy reports whether a create or remove operation is running.
func (m *Model) Busy() bool { return m.operationCancel != nil }

// Cancel interrupts an operation; Update still handles its eventual cleanup result.
func (m *Model) Cancel() {
	if m.operationCancel != nil {
		m.operationCancel()
	}
}

// Modal reports whether a form is handling keyboard input.
func (m *Model) Modal() bool { return m.create != nil || m.remove != nil }

// Creating reports whether the creation flow is active, including its thread chooser.
func (m *Model) Creating() bool { return m.create != nil }

// ClearNotice dismisses the previous operation's message when switching sections.
func (m *Model) ClearNotice() { m.notice = "" }

func (m *Model) beginOperation(ctx context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	m.operationCancel = cancel

	return ctx
}

func (m *Model) finishOperation() {
	m.operationCancel()
	m.operationCancel = nil
}

// SetAgents refreshes worktree activity and the fork chooser.
func (m *Model) SetAgents(data agents.Snapshot, origin string) {
	m.data, m.originThread = data, origin
	m.updateTreeList(m.Panel.List.SelectedID())

	if data.Err != nil {
		if m.create != nil {
			m.create.originPending = false
		}

		return
	}

	m.updateThreadChoices()
}

// SetSize sizes the section and any active form to the shared content area.
func (m *Model) SetSize(width, rows int) {
	m.width, m.rows = width, rows
	m.Panel.SetSize(width, rows)
	m.updateWorktreeDetails()
	m.updateRemovalDetails()

	if m.create != nil {
		m.create.setWidth(width + 2)
		m.updateThreadChoices()
	}
}

// Update handles section input and applies discovery, status, and form results.
func (m *Model) Update(ctx context.Context, message tea.Msg) tea.Cmd {
	var cmd tea.Cmd

	selected := m.Panel.List.SelectedID()

	switch msg := message.(type) {
	case treeLoadedMsg:
		m.loading = false
		if msg.err != nil {
			m.treeError = msg.err.Error()
			return nil
		}

		// Keep remote rows selectable until each host replies. Dropping them
		// here would redirect Enter to the first local checkout during refresh.
		m.byHost[""] = msg.items
		m.treeError = ""
		m.preferred = msg.path
		selected = msg.path
		cmd = m.loadTreeStatus(ctx)
	case treeStatusMsg:
		if msg.generation != m.treeGeneration {
			return nil
		}

		item := &m.byHost[""][msg.index]

		item.Status, item.Changes = "clean", msg.changes
		if msg.changes != "" {
			item.Status = "dirty"
		}

		if msg.err != nil {
			item.Status, item.StatusError = "unknown", msg.err.Error()
		}

		if m.nextStatus < len(m.byHost[""]) {
			cmd = m.treeStatusCommand(ctx, m.nextStatus)
			m.nextStatus++
		}
	case treeSessionsMsg:
		if msg.generation != m.treeGeneration {
			return nil
		}

		m.sessionsReady = true
		for host, items := range m.byHost {
			if _, connected := msg.masters[host]; host != "" && !connected {
				delete(m.byHost, host)
				continue
			}

			for i := range items {
				items[i].Session = worktree.MatchSession(items[i], msg.sessions)
			}
		}

		if msg.err != nil {
			m.treeError = msg.err.Error()
		}

		m.pendingHosts = len(msg.masters)

		commands := make([]tea.Cmd, 0, m.pendingHosts)
		for host, master := range msg.masters {
			commands = append(commands, m.tasks.Track(func() tea.Msg {
				items, err := worktree.DiscoverRemote(ctx, master)
				for i := range items {
					items[i].Session = worktree.MatchSession(items[i], msg.sessions)
				}

				return remoteLoadedMsg{generation: msg.generation, host: host, items: items, err: err}
			}))
		}

		cmd = tea.Batch(commands...)
	case remoteLoadedMsg:
		if msg.generation != m.treeGeneration {
			return nil
		}

		m.pendingHosts--
		if msg.err != nil {
			m.treeError = msg.host + ": " + msg.err.Error()
		}

		m.byHost[msg.host] = msg.items

		if _, ok := m.Find(m.preferred); ok {
			selected = m.preferred
			m.preferred = ""
		}
	case createdMsg:
		m.finishOperation()
		return m.created(msg)
	case removedMsg:
		m.finishOperation()
		return m.removed(msg)
	case plannedMsg:
		if m.remove != nil && msg.version == m.planVersion {
			m.remove.plan, m.remove.err, m.remove.checking = msg.plan, msg.err, false
			m.updateRemovalDetails()
		}

		return nil
	case tea.KeyPressMsg:
		if m.Busy() {
			return nil
		}

		if m.create != nil {
			return m.createKey(ctx, msg)
		}

		if m.remove != nil {
			return m.removeKey(ctx, msg)
		}

		cmd := m.Panel.Update(msg)
		if selected != m.Panel.List.SelectedID() {
			m.preferred, m.navigated, m.notice = "", true, ""
		}

		m.updateWorktreeDetails()

		return cmd
	default:
		if m.create != nil && !m.create.picking {
			return m.create.updateInput(message)
		}

		return nil
	}

	m.updateTreeList(selected)

	return cmd
}

type (
	treeLoadedMsg struct {
		items []worktree.Info
		path  string
		err   error
	}
	treeStatusMsg struct {
		index      int
		changes    string
		generation uint64
		err        error
	}
	treeSessionsMsg struct {
		sessions   []tmux.Session
		masters    map[string]sshmux.Master
		generation uint64
		err        error
	}
	remoteLoadedMsg struct {
		host       string
		items      []worktree.Info
		generation uint64
		err        error
	}
)

func (m *Model) loadTreeStatus(ctx context.Context) tea.Cmd {
	m.treeGeneration++
	m.nextStatus = min(4, len(m.byHost[""]))
	m.sessionsReady = false
	m.pendingHosts = 0
	generation := m.treeGeneration

	commands := make([]tea.Cmd, 0, 1+m.nextStatus)

	commands = append(commands, func() tea.Msg {
		sessions, err := tmux.ListSessions(ctx)

		msg := treeSessionsMsg{sessions: sessions, generation: generation, err: err}
		if len(sessions) > 0 {
			msg.masters, msg.err = agents.ConnectedHosts(ctx)
		}

		return msg
	})
	for i := range m.nextStatus {
		commands = append(commands, m.treeStatusCommand(ctx, i))
	}

	return tea.Batch(commands...)
}

func (m *Model) treeStatusCommand(ctx context.Context, index int) tea.Cmd {
	path, generation := m.byHost[""][index].Path, m.treeGeneration

	return func() tea.Msg {
		changes, err := git.StatusShort(ctx, path)
		return treeStatusMsg{index: index, changes: changes, generation: generation, err: err}
	}
}

// Reload refreshes worktrees and preserves the requested selection.
func (m *Model) Reload(path string) tea.Cmd {
	if m.loading {
		return nil
	}

	m.loading = true

	return func() tea.Msg {
		items, err := worktree.Discover(m.root)
		return treeLoadedMsg{items: items, path: path, err: err}
	}
}

func (m *Model) updateTreeList(location string) {
	var items []tui.ListItem

	for _, host := range slices.Sorted(maps.Keys(m.byHost)) {
		for _, item := range m.byHost[host] {
			style, state, _ := worktreeStateStyle(item.Status)

			group := item.Repo
			if host != "" {
				group = host + " · " + item.Repo
			}

			items = append(items, tui.ListItem{
				ID: item.Location(), Group: group, Title: item.Name, Subtitle: item.Branch, Status: state, StatusStyle: style,
				SubtitlePrefix: m.agentSummary(item),
			})
		}
	}

	m.Panel.List.SetItems(items, location)
	m.updateWorktreeDetails()
}

// Selected returns the checkout selected in the worktree list.
func (m *Model) Selected() (worktree.Info, bool) {
	return m.Find(m.Panel.List.SelectedID())
}

// Find locates a managed checkout by its host-qualified path.
func (m *Model) Find(location string) (worktree.Info, bool) {
	for _, items := range m.byHost {
		for _, item := range items {
			if item.Location() == location {
				return item, true
			}
		}
	}

	return worktree.Info{}, false
}

func (m *Model) updateWorktreeDetails() {
	m.Panel.Details.SetContent(m.worktreeDetails(m.Panel.Details.Width()))
}
