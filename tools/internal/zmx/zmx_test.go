package zmx_test

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/ddeville/scripts/tools/internal/zmx"
)

func TestInventory(t *testing.T) {
	t.Parallel()

	list, err := zmx.Parse("  name=term\terr=Timeout\tstatus=unreachable\n  name=attached\tpid=1\tclients=2\n  name=empty\tclients=0\n")

	want := zmx.Inventory{"term": zmx.Unreachable, "attached": zmx.Attached, "empty": zmx.Detached}
	if err != nil || !maps.Equal(list, want) {
		t.Fatalf("inventory = %v, %v, want %v", list, err, want)
	}

	if _, err := zmx.Parse("not a listing\n"); err == nil {
		t.Fatal("accepted invalid inventory")
	}
}

func TestAttachStartsRequestedProgram(t *testing.T) {
	t.Parallel()

	// Simulate zmx running the requested program, or using SHELL by default.
	bin := fakeZmx(t, `
[ "$1" = attach ] && [ "$2" = "$EXPECTED_ID" ] || exit 2
[ "$PWD" = "$PROJECT" ] || exit 3
shift 2
[ "$#" = 0 ] || exec "$@"
printf '%s' "$SHELL"
`)

	for _, name := range []string{"codex", "editor"} {
		const script = `#!/bin/sh
printf '%s' "${0##*/}($*) $SHELL"
`
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil { // #nosec G306 -- Executable test fixture.
			t.Fatal(err)
		}
	}

	home := filepath.Join(t.TempDir(), "remote home")
	fish := filepath.Join(home, ".local/bin/fish")

	if err := os.MkdirAll(filepath.Dir(fish), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("/bin/sh", fish); err != nil {
		t.Fatal(err)
	}

	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ role, home, want string }{
		{"repo", home, fish},
		{"shell", home, fish},
		{"shell", t.TempDir(), "/bin/sh"},
		{"editor", home, "editor(--wait) /bin/sh"},
		{"codex", home, "codex() /bin/sh"},
	} {
		id := zmx.NewID("tm-1234567890abcdef1234.", tc.role)
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", zmx.Attach(id, project)) // #nosec G204 -- Fixed test arguments.
		cmd.Env = []string{"HOME=" + tc.home, "PATH=" + bin, "SHELL=/bin/sh", "EDITOR=editor --wait", "PROJECT=" + project, "EXPECTED_ID=" + id}

		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "\x00"+tc.want {
			t.Errorf("attach %s with HOME=%q: got %q, %v, want %q", tc.role, tc.home, out, err, tc.want)
		}
	}
}

func TestReattachDoesNotRestartVanishedProgram(t *testing.T) {
	t.Parallel()

	// It existed at "get", but zmx now has to start a fresh terminal.
	bin := fakeZmx(t, `
[ "$1" != get ] || exit 0
[ "$1" = attach ] || exit 2
printf 'attaching'
shift 2
exec "$@"
`)
	id := zmx.NewID("tm-1234567890abcdef1234.", "codex")
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", zmx.Attach(id, "")) // #nosec G204 -- Fixed test arguments.
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + bin}

	out, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 || string(out) != "\x00attaching" {
		t.Fatalf("expected the replacement terminal to exit immediately, got %q, %v", out, err)
	}
}

func TestAttachReservesExit255ForSSH(t *testing.T) {
	t.Parallel()

	bin := fakeZmx(t, `exit "$TEST_EXIT"`)
	command := zmx.Attach("tm-1234567890abcdef1234.repo-AAAAAAAAAAAAA", "/")

	for _, tc := range []struct{ remote, want int }{{42, 42}, {255, 1}} {
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", command) // #nosec G204 -- Fixed test arguments.
		cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + bin, "TEST_EXIT=" + strconv.Itoa(tc.remote)}

		if exit, ok := errors.AsType[*exec.ExitError](cmd.Run()); !ok || exit.ExitCode() != tc.want {
			t.Fatalf("zmx exit %d produced %v, want status %d", tc.remote, cmd.ProcessState, tc.want)
		}
	}
}

func fakeZmx(t *testing.T, script string) string {
	t.Helper()

	bin := t.TempDir()
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(bin, "zmx"), []byte("#!/bin/sh\n"+script), 0o700); err != nil { // #nosec G306 -- Executable test fixture.
		t.Fatal(err)
	}

	return bin
}
