//nolint:testpackage // Exercise workspace planning and recovery without an external server.
package remote

import (
	"reflect"
	"slices"
	"testing"

	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

func TestRemovalTargetsFollowMovedAndDetachedTerminals(t *testing.T) {
	t.Parallel()

	w := Workspace{Host: "dev", Path: "/api/side", Name: "side"}
	detached := zmx.NewID(w.prefix(), "repo")
	w.Name = "review"
	moved := zmx.NewID(w.prefix(), "editor")
	w.Path = "/other/side"
	other := zmx.NewID(w.prefix(), "editor")

	sessions := []tmux.Session{
		{ID: "$1", Remote: `{"host":"dev","path":"/api/side","name":"review","connection":"a"}`},
		{ID: "$2", Name: "mixed"},
	}
	panes := map[string]tmux.Attachment{
		"%1": {SessionID: "$1", Host: "dev", Terminal: other},
		"%2": {SessionID: "$2", Host: "dev", Terminal: moved},
		"%3": {SessionID: "$2"},
	}
	inventory := zmx.Inventory{detached: zmx.Detached, moved: zmx.Attached, other: zmx.Attached, "manual": zmx.Attached}

	affected, ids, err := removalTargets("dev", "/api/side", sessions, panes, inventory)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{moved, detached}
	slices.Sort(want)

	if !slices.Equal(ids, want) || !slices.Equal(affected, sessions[1:]) {
		t.Fatalf("removal would affect sessions %v and terminals %v, want only the mixed session and %v", affected, ids, want)
	}
}

func TestPlanRestoresMovedAndUnattachedSurvivors(t *testing.T) {
	t.Parallel()

	s := remoteSession{Host: "devbox", Path: "/work/api", Name: "api", Connection: "new", target: tmux.Session{ID: "$0"}}
	moved := s.prefix() + "editor-AAAAAAAAAAAAA"
	first := s.prefix() + "shell-AAAAAAAAAAAAA"
	second := s.prefix() + "shell-BBBBBBBBBBBBB"
	other := Workspace{Host: s.Host, Path: s.Path, Name: "other"}.prefix() + "repo-AAAAAAAAAAAAA"
	inventory := zmx.Inventory{moved: zmx.Detached, first: zmx.Detached, second: zmx.Detached, other: zmx.Attached}
	p := tmux.Attachment{ID: "%4", SessionID: "$1", Host: s.Host, Connection: "old", Terminal: moved, Dead: true}

	plan, err := s.plan(map[string]tmux.Attachment{p.ID: p}, inventory, true)
	if err != nil {
		t.Fatal(err)
	}

	want := []window{{role: "editor", terminal: moved, pane: p}, {role: "shell", terminal: first}, {role: "shell", terminal: second}}
	if !reflect.DeepEqual(plan.start, want) {
		t.Fatalf("start = %v, want %v", plan.start, want)
	}
}

func TestMovedPaneDoesNotLeaveTargetUnusable(t *testing.T) {
	t.Parallel()

	s := remoteSession{Host: "devbox", Path: "/work", Name: "work", Connection: "a", target: tmux.Session{ID: "$0"}}
	panes := map[string]tmux.Attachment{
		"%1": {ID: "%1", SessionID: "$0", Host: s.Host, Terminal: zmx.NewID(s.prefix(), "repo"), Dead: true},
		"%2": {ID: "%2", SessionID: "$1", Host: s.Host, Terminal: zmx.NewID(s.prefix(), "codex")},
	}

	got, err := s.plan(panes, zmx.Inventory{panes["%2"].Terminal: zmx.Attached}, false)
	if err != nil || got.live || got.rebuild || !reflect.DeepEqual(got.start, []window{{role: "shell"}}) {
		t.Fatalf("target needs one shell alongside the moved pane, got %+v, %v", got, err)
	}
}

func TestPlanAfterRemoteRestart(t *testing.T) {
	t.Parallel()

	s := remoteSession{Host: "devbox", Path: "/work", Name: "work", Connection: "a", target: tmux.Session{ID: "$0"}}
	p := tmux.Attachment{ID: "%1", Host: s.Host, Connection: "a", Terminal: s.prefix() + "repo-AAAAAAAAAAAAA", Dead: true}

	panes := map[string]tmux.Attachment{p.ID: p}
	for _, tc := range []struct {
		bare bool
		want []window
	}{
		{false, []window{{role: "repo"}, {role: "editor"}, {role: "codex"}}},
		{true, []window{{role: "shell"}}},
	} {
		got, err := s.plan(panes, zmx.Inventory{}, tc.bare)
		if err != nil {
			t.Fatal(err)
		}

		if !got.rebuild || !reflect.DeepEqual(got.start, tc.want) || !slices.Equal(got.ended, []tmux.Attachment{p}) {
			t.Fatalf("bare=%t plan=%+v", tc.bare, got)
		}
	}
}

func TestReopenSelectsTheSessionEvenAfterRename(t *testing.T) {
	t.Parallel()

	sessions := []tmux.Session{
		{ID: "$1", Name: "renamed", Remote: `{"host":"dev","path":"/work/api","name":"api","request":"./api","connection":"a"}`},
		{ID: "$2", Remote: `{"host":"dev","path":"/work/api","name":"scratch","request":"./api","connection":"b"}`},
		{ID: "$3", Remote: `{"host":"dev","path":"/other/api","name":"api","request":"./other/api","connection":"c"}`},
		{ID: "$4", Remote: `{"host":"other","path":"/work/api","name":"api","request":"./api","connection":"d"}`},
	}

	for _, tc := range []struct{ dir, name, connection string }{
		{"./new", "", ""},
		{"./api", "", "a"},
		{"/work/api", "api", "a"},
		{"./api", "scratch", "b"},
		{"./other/api", "", "c"},
	} {
		if _, s := matchingSessions(sessions, "dev", tc.dir, tc.name); s.Connection != tc.connection {
			t.Errorf("reopen %s %q selected %q, want %q", tc.dir, tc.name, s.Connection, tc.connection)
		}
	}
}
