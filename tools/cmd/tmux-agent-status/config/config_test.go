package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/config"
)

func TestLoadNotificationMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	check := func(want string) {
		t.Helper()

		cfg, err := config.Load()
		if err != nil || cfg.Notifications.Mode != want {
			t.Fatalf("expected %q, got %+v, %v", want, cfg, err)
		}
	}

	check("desktop")
	writeConfig(t, filepath.Join(home, ".config"), "mode: off")
	check("off")

	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	check("desktop")

	for _, mode := range []string{"tmux", "both", "off", "desktop"} {
		writeConfig(t, xdg, "mode: "+mode)
		check(mode)
	}
}

func TestRejectInvalidSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	for _, setting := range []string{"mode: unknown", "mod: off", "mode: [", "mode: off\n---\nnotifications:\n  mode: desktop"} {
		path := writeConfig(t, dir, setting)
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("expected a config error identifying %s for %q, got %v", path, setting, err)
		}
	}
}

func writeConfig(t *testing.T, dir, setting string) string {
	t.Helper()

	path := filepath.Join(dir, "tmux-agent-status", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("notifications:\n  "+setting+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}
