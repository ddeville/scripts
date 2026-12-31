//nolint:testpackage // Test matching without invoking the user's tmux server.
package agents

import (
	"maps"
	"reflect"
	"testing"

	"github.com/ddeville/scripts/tools/internal/tmux"
)

func TestMatchPanesDoesNotGuess(t *testing.T) {
	t.Parallel()

	first := "12345678-1234-1234-1234-123450000000"
	collision := "12345678-1234-1234-1234-123450000001"
	unique := "87654321-1234-1234-1234-123450000000"
	ids := []string{first, collision, unique}
	panes := []tmux.Pane{
		{ID: "%1", Command: "codex", Title: "project | " + first},
		{ID: "%2", Command: "codex", Title: first},
		{ID: "%3", Command: "codex", Title: "12345678-1234-1234-1234-12345..."},
		{ID: "%4", Command: "codex", Title: "87654321-1234-1234-1234-12345..."},
		{ID: "%5", Command: "fish", Title: unique},
		{ID: "%6", Command: "codex", Title: unique[:8]},
	}

	want := map[string][]string{first: {"%1", "%2"}, unique: {"%4"}}
	if got := matchPanes(ids, panes); !reflect.DeepEqual(got, want) {
		t.Fatalf("pane matches = %v, want %v; ambiguous titles must be ignored and duplicate panes preserved", got, want)
	}
}

func TestPanesMatchOnlyTheirOwnDaemon(t *testing.T) {
	t.Parallel()

	const (
		id       = "12345678-1234-1234-1234-123450000000"
		other    = "12345678-1234-1234-1234-123450000001"
		short    = "project | 12345678-1234-1234-1234-12345..."
		host     = "ssh://dev@127.0.0.1:2222"
		terminal = "tm-1234567890abcdef1234.shell-AAAAAAAAAAAAA"
	)

	// The same ID is loaded locally and on two hosts. Its prefix is unique
	// only on the first host, and the manually started shell is linked twice.
	ids := []string{id, other, host + "#" + id, "box#" + id, "box#" + other}
	remote := tmux.Pane{ID: "%2", Command: "ssh", Title: short, Host: host, Connection: "first", Terminal: terminal}
	panes := []tmux.Pane{
		{ID: "%1", Command: "codex", Title: id, CodexRemoteHost: "stale"},
		remote, remote,
		{ID: "%3", Command: "codex-remote", Title: short, CodexRemoteHost: "box"},
		{ID: "%4", Command: "ssh", Title: id},
		{ID: "%5", Command: "ssh", Title: id, Host: host, Connection: "third", Terminal: terminal, Dead: true},
		{ID: "%6", Command: "ssh", Title: id, Host: "unknown", Connection: "invalid"},
		{ID: "%7", Command: "ssh", Title: other, Host: host, Connection: "another-workspace", Terminal: "tm-abcdef1234567890abcd.codex-BBBBBBBBBBBBB"},
		{ID: "%8", Command: "codex-remote", Title: short, CodexRemoteHost: host},
		{ID: "%9", Command: "codex-remote", Title: id},
	}

	want := map[string][]string{id: {"%1"}, host + "#" + id: {"%2", "%8"}}
	if got := matchPanes(ids, panes); !reflect.DeepEqual(got, want) {
		t.Fatalf("pane matches = %v, want %v", got, want)
	}

	// Standalone clients and workspaces on the same host share one query.
	queries := make(map[string]source)

	for server, group := range sources(panes) {
		for _, pane := range group {
			queries[pane.ID] = server
		}
	}

	shared := source{host: host, connection: "first"}

	wantQueries := map[string]source{
		"%1": {}, "%3": {host: "box", connection: "codex-remote"},
		"%2": shared, "%7": shared, "%8": shared,
	}
	if !maps.Equal(queries, wantQueries) {
		t.Fatalf("queries by pane = %v, want %v", queries, wantQueries)
	}
}
