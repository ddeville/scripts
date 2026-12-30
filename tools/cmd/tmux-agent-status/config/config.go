// Package config loads user settings for tmux-agent-status.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

// Config is shared by all clients of the same tmux server.
type Config struct {
	Notifications Notifications `yaml:"notifications"`
}

// Notifications selects which outputs receive changes from the monitor.
type Notifications struct {
	Mode string `yaml:"mode"`
}

// Load uses the desktop notification default when no config is installed.
func Load() (Config, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return Config{}, fmt.Errorf("locate home: %w", err)
		}

		dir = filepath.Join(home, ".config")
	}

	var cfg Config

	cfg.Notifications.Mode = "desktop"

	const name = "tmux-agent-status/config.yaml"

	path := filepath.Join(dir, name)

	file, err := os.DirFS(dir).Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}

	if err != nil {
		return Config{}, fmt.Errorf("open %s: %w", path, err)
	}

	defer func() { _ = file.Close() }()

	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)

	if err := decoder.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("decode %s: %w", path, err)
	}

	if err := decoder.Decode(new(Config)); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("%w: expected one YAML document in %s", os.ErrInvalid, path)
	}

	switch cfg.Notifications.Mode {
	case "desktop", "tmux", "both", "off":
		return cfg, nil
	default:
		return Config{}, fmt.Errorf("%w: %s: notifications.mode must be desktop, tmux, both, or off (got %q)", os.ErrInvalid, path, cfg.Notifications.Mode)
	}
}
