package shell_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/ddeville/scripts/tools/internal/shell"
)

func TestJoinThroughLoginShell(t *testing.T) {
	t.Parallel()

	args := []string{"", "work/api's branch", "a\\\\b\\", "\n$HOME $(echo bad); (echo bad) #"}
	line := "exec printf '%s\\000' " + shell.Join(args...)

	for _, program := range []string{"sh", "fish"} {
		t.Run(program, func(t *testing.T) {
			t.Parallel()

			var flags []string

			if program == "fish" {
				if _, err := exec.LookPath(program); err != nil {
					t.Skip("fish unavailable")
				}

				flags = append(flags, "--no-config")
			}

			cmd := exec.CommandContext(t.Context(), program, append(flags, "-c", line)...) // #nosec G204 -- Fixed shells and test data.
			cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}

			if out, err := cmd.Output(); err != nil || string(out) != strings.Join(args, "\x00")+"\x00" {
				t.Fatalf("arguments = %q, err = %v", out, err)
			}
		})
	}
}
