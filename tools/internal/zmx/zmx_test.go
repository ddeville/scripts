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
