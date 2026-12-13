//nolint:testpackage // Exercise workspace planning and recovery without an external server.
package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

func TestDiscoveryKeepsItsSlotUntilPanesStart(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	const ssh = `#!/bin/sh
case " $* " in *" -O check "*) exit 0 ;; *" -a "*" -oProxyCommand=false "*) ;; *) exit 1 ;; esac
mkdir slot 2>/dev/null || { echo "Session open refused by peer" >&2; exit 255; }
trap 'rmdir slot' EXIT
for arg do command=$arg; done
sh -c "$command"
`
	if err := os.WriteFile("ssh", []byte(ssh), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	dest := sshmux.Master{Host: "devbox", Socket: filepath.Join(dir, "master")}

	if err := os.WriteFile("zmx", []byte("#!/bin/sh\necho 'name=term\tclients=0'\n"), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	m, err := acquire(t.Context(), dest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()

	if err := m.inspect(t.Context(), "", dir); err != nil {
		t.Fatal(err)
	}

	if m.inventory["term"] != zmx.Detached || m.dir != dir {
		t.Fatalf("inventory %v in %s", m.inventory, m.dir)
	}

	query := func() error {
		c, err := dest.OpenControl(t.Context(), "true")
		if err != nil {
			return fmt.Errorf("query slot: %w", err)
		}

		return c.Close()
	}
	if err := query(); !errors.Is(err, sshmux.ErrChannelRefused) {
		t.Fatalf("expected refusal while session held, got %v", err)
	}

	m.close()

	if err := query(); err != nil {
		t.Fatalf("session not released: %v", err)
	}
}

func TestPlanRestoresMovedAndUnattachedSurvivors(t *testing.T) {
	t.Parallel()

	s := remoteSession{Host: "devbox", Path: "/work/api", Name: "api", Connection: "new"}
	moved := s.prefix() + "editor-AAAAAAAAAAAAA"
	first := s.prefix() + "shell-AAAAAAAAAAAAA"
	second := s.prefix() + "shell-BBBBBBBBBBBBB"
	other := workspace{Host: s.Host, Path: s.Path, Name: "other"}.prefix() + "repo-AAAAAAAAAAAAA"
	inventory := zmx.Inventory{moved: zmx.Detached, first: zmx.Detached, second: zmx.Detached, other: zmx.Attached}
	p := tmux.Attachment{ID: "%4", Host: s.Host, Connection: "old", Terminal: moved, Dead: true, NeedsSignIn: true}

	plan, err := s.plan(map[string]tmux.Attachment{p.ID: p}, inventory, openBare)
	if err != nil {
		t.Fatal(err)
	}

	want := []window{{role: "editor", terminal: moved, pane: p}, {role: "shell", terminal: first}, {role: "shell", terminal: second}}
	if !slices.Equal(plan.start, want) {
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

	got, err := s.plan(panes, zmx.Inventory{panes["%2"].Terminal: zmx.Attached}, openProject)
	if err != nil || got.live || got.rebuild || !slices.Equal(got.start, []window{{role: "shell"}}) {
		t.Fatalf("target needs one shell alongside the moved pane, got %+v, %v", got, err)
	}
}

func TestPlanAfterRemoteRestart(t *testing.T) {
	t.Parallel()

	s := remoteSession{Host: "devbox", Path: "/work", Name: "work", Connection: "a", target: tmux.Session{ID: "$0"}}
	p := tmux.Attachment{ID: "%1", Host: s.Host, Connection: "a", Terminal: s.prefix() + "repo-AAAAAAAAAAAAA", Dead: true, ExitStatus: "255"}

	panes := map[string]tmux.Attachment{p.ID: p}
	for _, tc := range []struct {
		mode planMode
		want []window
	}{
		{reconnectOnly, nil},
		{openProject, []window{{role: "repo"}, {role: "editor"}, {role: "codex"}}},
		{openBare, []window{{role: "shell"}}},
	} {
		got, err := s.plan(panes, zmx.Inventory{}, tc.mode)
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(got.start, tc.want) || !slices.Equal(got.ended, []tmux.Attachment{p}) {
			t.Fatalf("mode=%d plan=%+v", tc.mode, got)
		}
	}
}

func TestRecoverySkipsMissingAndDefersUnreachable(t *testing.T) {
	t.Parallel()

	s := remoteSession{Host: "devbox", Connection: "a"}

	panes := map[string]tmux.Attachment{}
	for _, role := range roles {
		panes[role] = tmux.Attachment{Host: s.Host, Connection: "a", ID: role, Terminal: zmx.NewID(s.prefix(), role), Dead: true, ExitStatus: "255"}
	}

	inventory := zmx.Inventory{panes["editor"].Terminal: zmx.Unreachable, panes["shell"].Terminal: zmx.Detached}

	got, err := s.plan(panes, inventory, reconnectOnly)
	if err != nil {
		t.Fatal(err)
	}

	if len(got.ended) != 2 || !slices.Equal(got.deferred, []string{"editor"}) || len(got.start) != 1 || got.start[0].pane != panes["shell"] {
		t.Fatalf("recovery plan = %+v", got)
	}
}

func TestReopenSelectsTheSessionEvenAfterRename(t *testing.T) {
	t.Parallel()

	sessions := []tmux.Session{
		{ID: "$1", Name: "renamed", Remote: `{"host":"dev","path":"/work/api","name":"api","request":"./api","connection":"a"}`},
		{ID: "$2", Remote: `{"host":"dev","path":"/work/api","name":"scratch","request":"./api","connection":"b"}`},
		{ID: "$3", Remote: `{"host":"dev","path":"/other/api","name":"api","request":"./other/api","connection":"c"}`},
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

func TestRecoveryOnlyRetriesSSHFailuresOnThisConnection(t *testing.T) {
	t.Parallel()

	const terminal = "tm-1234567890abcdef1234.shell-AAAAAAAAAAAAA"

	panes := map[string]tmux.Attachment{
		"%1": {ID: "%1", Host: "dev", Connection: "a", Terminal: terminal, Dead: true, ExitStatus: "255"},
		"%2": {ID: "%2", Host: "dev", Connection: "a", Terminal: terminal, Dead: true, ExitStatus: "1"},
		"%3": {ID: "%3", Host: "dev", Connection: "a", Terminal: terminal},
		"%4": {ID: "%4", Host: "dev", Connection: "b", Terminal: terminal, Dead: true, ExitStatus: "255"},
		"%5": {ID: "%5", Host: "dev", Connection: "a", Dead: true, ExitStatus: "255"},
		"%6": {ID: "%6", Host: "dev", Connection: "a", Terminal: terminal, Dead: true, ExitStatus: "255", NeedsSignIn: true},
	}

	s := remoteSession{Host: "dev", Connection: "a"}

	got, err := s.plan(panes, zmx.Inventory{terminal: zmx.Detached}, reconnectOnly)
	if err != nil {
		t.Fatal(err)
	}

	if len(got.start) != 1 || got.start[0].pane != panes["%1"] {
		t.Fatalf("retry = %v", got.start)
	}
}

func TestFailedPaneLookupKeepsReattachmentRetryable(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // tmux is unavailable before the helper can record a new connection.

	const terminal = "tm-1234567890abcdef1234.shell-AAAAAAAAAAAAA"
	for request, want := range map[string]int{terminal: 255, "shell": 1} {
		code, err := AttachPane(t.Context(), request, "")
		if err == nil || code != want {
			t.Fatalf("attachPane(%s) = %d, %v, want status %d", request, code, err, want)
		}
	}
}

func TestReconnectRetriesLookupAndExitsWithServer(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)

	const script = `#!/bin/sh
if [ -f failed ]; then
    : > stopped
    echo "no server running on /test" >&2
fi
: > failed
exit 1
`
	if err := os.WriteFile("tmux", []byte(script), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	dest := sshmux.Master{Host: "dev", ID: "abc", Socket: filepath.Join(dir, "ssh")}
	if err := reconnect(ctx, dest); err != nil || ctx.Err() != nil {
		t.Fatalf("reconnect = %v, context = %v", err, ctx.Err())
	}

	if _, err := os.Stat("stopped"); err != nil {
		t.Fatal("reconnect did not retry the failed lookup")
	}
}
