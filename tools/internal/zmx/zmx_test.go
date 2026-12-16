package zmx_test

import (
	"errors"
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
	if err != nil || list["term"] != zmx.Unreachable || list["attached"] != zmx.Attached || list["empty"] != zmx.Detached || list["none"] != zmx.Missing {
		t.Fatalf("inventory %v: %v", list, err)
	}

	if _, err := zmx.Parse("not a listing\n"); err == nil {
		t.Fatal("accepted invalid inventory")
	}
}

func TestAttachPrefersFishForNewShells(t *testing.T) {
	t.Parallel()

	// Isolate the remote PATH so the host's Fish cannot affect the fallback.
	bin := t.TempDir()
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(bin, "zmx"), []byte("#!/bin/sh\nprintf '%s' \"$SHELL\"\n"), 0o700); err != nil {
		t.Fatal(err)
	} // #nosec G306 -- Executable test fixture.

	home := filepath.Join(t.TempDir(), "remote home")
	fish := filepath.Join(home, ".local/bin/fish")

	if err := os.MkdirAll(filepath.Dir(fish), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("/bin/sh", fish); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ role, home, dir, want string }{
		{"repo", home, "/", fish},
		{"shell", home, "/", fish},
		{"shell", t.TempDir(), "/", "/bin/sh"},
		{"shell", home, "", "/bin/sh"},
		{"editor", home, "/", "/bin/sh"},
		{"codex", home, "/", "/bin/sh"},
	} {
		id := zmx.NewID("tm-1234567890abcdef1234.", tc.role)
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", zmx.Attach(id, tc.dir)) // #nosec G204 -- Fixed test arguments.
		cmd.Env = []string{"HOME=" + tc.home, "PATH=" + bin, "SHELL=/bin/sh"}

		if out, err := cmd.Output(); err != nil || string(out) != "\x00"+tc.want {
			t.Errorf("attach %s in %q: got %q, %v, want shell %q", tc.role, tc.dir, out, err, tc.want)
		}
	}
}

func TestAttachReservesExit255ForSSH(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	if err := os.WriteFile(filepath.Join(dir, "zmx"), []byte("#!/bin/sh\nexit \"$TEST_EXIT\"\n"), 0o700); err != nil {
		t.Fatal(err)
	} // #nosec G306 -- Executable test fixture.

	command := zmx.Attach("tm-1234567890abcdef1234.repo-AAAAAAAAAAAAA", "/")
	for _, tc := range []struct{ remote, want int }{{42, 42}, {255, 1}} {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", command) // #nosec G204 -- Fixed test arguments.
		cmd.Env = append(cmd.Environ(), "TEST_EXIT="+strconv.Itoa(tc.remote))

		if exit, ok := errors.AsType[*exec.ExitError](cmd.Run()); !ok || exit.ExitCode() != tc.want {
			t.Fatalf("zmx exit %d produced %v, want status %d", tc.remote, cmd.ProcessState, tc.want)
		}
	}
}
