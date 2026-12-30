// Package testgit runs Git in disposable test repositories.
package testgit

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Isolate prevents inherited Git overrides from redirecting fixture writes
// to another checkout or loading the user's hooks and filters.
func Isolate(t *testing.T) {
	t.Helper()

	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, "") // Register restoration before unsetting the variable.

			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
}

// Run runs a fixture command and returns its trimmed output.
func Run(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 G702 -- Fixed test commands in temporary repositories.
	cmd.Dir = dir

	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, output)
	}

	return strings.TrimSpace(string(output))
}
