//nolint:testpackage // Deliver picker results in the order they arrive during a refresh.
package worktrees

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/tui"
	"github.com/ddeville/scripts/tools/internal/worktree"
)

func TestCreateFromRemoteRepoDuringDiscovery(t *testing.T) {
	t.Setenv(tmux.RemoteEnv, `{"host":"devbox","path":"/src/api","name":"api","connection":"project"}`)
	m := New(t.TempDir(), "/local", &tui.Tasks{})
	m.SetSize(100, 24)

	// The repo itself has no worktree row. The first result is local.
	local := worktree.Info{Repo: "api", Name: "side", Path: "/local/api/side"}
	other := worktree.Info{Repo: "api", Name: "other", Path: "/local/api/other"}
	m.Update(t.Context(), treeLoadedMsg{items: []worktree.Info{local, other}})
	m.BeginCreate("", false, true)

	if m.create.host != "devbox" || m.create.inputs[1].Value() != "/src/api" {
		t.Fatalf("create would run in %s:%s", m.create.host, m.create.inputs[1].Value())
	}

	// Explicit navigation takes precedence over the originating workspace.
	m.Update(t.Context(), tea.KeyPressMsg{Code: tea.KeyEsc})
	m.Update(t.Context(), tea.KeyPressMsg{Code: tea.KeyDown})
	m.BeginCreate("", false, true)

	if m.create.host != "" || m.create.inputs[1].Value() != other.Path {
		t.Fatalf("ignored local selection, got %s:%s", m.create.host, m.create.inputs[1].Value())
	}
}

func TestRemoteSelectionDuringRefresh(t *testing.T) {
	t.Parallel()

	local := worktree.Info{Repo: "api", Name: "side", Path: "/src/worktrees/api/side"}
	dev := local
	dev.Host = "devbox"

	m := New(t.TempDir(), "", &tui.Tasks{})
	m.SetSize(100, 24)

	masters := map[string]sshmux.Master{dev.Host: {Host: dev.Host}}

	m.Update(t.Context(), treeLoadedMsg{items: []worktree.Info{local}})
	m.Update(t.Context(), treeSessionsMsg{masters: masters, generation: m.treeGeneration})
	m.Update(t.Context(), remoteLoadedMsg{host: dev.Host, items: []worktree.Info{dev}, generation: m.treeGeneration})
	m.Update(t.Context(), tea.KeyPressMsg{Code: 'j', Text: "j"})

	// Enter must still target the devbox while only the local refresh has
	// finished. A path-only selection would silently open the local copy.
	location := m.Panel.List.SelectedID()
	m.Update(t.Context(), treeLoadedMsg{items: []worktree.Info{local}, path: location})
	m.Update(t.Context(), treeSessionsMsg{masters: masters, generation: m.treeGeneration})

	if selected, ok := m.Selected(); !ok || selected.Host != dev.Host {
		t.Fatalf("Enter during refresh would open %+v", selected)
	}

	if cmd := m.BeginRemove(t.Context()); cmd == nil || m.remove == nil || m.remove.item.Location() != dev.Location() {
		t.Fatal("removal lost the remote selection during refresh")
	}
}
