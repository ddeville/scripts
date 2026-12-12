package zmx_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func TestRemoteExit255DoesNotTriggerReconnect(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	if err := os.WriteFile(filepath.Join(dir, "zmx"), []byte("#!/bin/sh\nexit 255\n"), 0o700); err != nil {
		t.Fatal(err)
	} // #nosec G306 -- Executable test fixture.

	cmd := exec.CommandContext(t.Context(), "sh", "-c", zmx.Attach("tm-1234567890abcdef1234.repo-AAAAAAAAAAAAA", "/")) // #nosec G204 -- Fixed test arguments.
	if exit, ok := errors.AsType[*exec.ExitError](cmd.Run()); !ok || exit.ExitCode() != 1 {
		t.Fatalf("zmx exit 255 was not reported as a program failure: %v", cmd.ProcessState)
	}
}
