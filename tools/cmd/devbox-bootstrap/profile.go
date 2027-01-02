package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/config"
	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
)

type profile struct {
	Mode    string     `yaml:"mode"`
	Tools   []string   `yaml:"tools"`
	Configs []string   `yaml:"configs"`
	Bin     binProfile `yaml:"bin"`
}

type binProfile struct {
	Scripts  bool     `yaml:"scripts"`
	Commands []string `yaml:"commands"`
}

func (b binProfile) selected() bool {
	return b.Scripts || len(b.Commands) > 0
}

func (b binProfile) addCommands(ctx context.Context, home, goarch string, files bundle.Files) (bundle.Files, error) {
	if files == nil {
		files = make(bundle.Files)
	}

	for index, name := range b.Commands {
		if slices.Contains(b.Commands[:index], name) {
			continue
		}

		path := "bin/" + name
		if _, exists := files[path]; exists {
			return nil, fmt.Errorf("%w: command %q conflicts with a bundled script", os.ErrExist, name)
		}

		files[path] = bundle.File{
			Executable: true,
			Open: func() (*os.File, error) {
				return devtools.Build(ctx, home, goarch, "./cmd/"+name)
			},
		}
	}

	return files, nil
}

func (p profile) empty() bool {
	return len(p.Tools) == 0 && len(p.Configs) == 0 && !p.Bin.selected()
}

var (
	errProfile   = errors.New("invalid devbox profile")
	errSelection = errors.New("choose either --profile or individual tool names")
	errNeedHost  = errors.New("remote profiles require --host")
	errLocalHost = errors.New("--host requires a remote profile")
)

func (opts options) selection(cmd *cobra.Command, home string, args []string) (profile, error) {
	p := profile{Mode: "local", Tools: args}
	if cmd.Flags().Changed("profile") {
		if len(args) != 0 {
			return profile{}, errSelection
		}

		loaded, err := loadProfile(home, opts.profile, cmd.ValidArgs)
		if err != nil {
			return profile{}, err
		}

		p = loaded
	}

	if p.Mode == "remote" && opts.host == "" {
		return profile{}, errNeedHost
	}

	if p.Mode == "local" && cmd.Flags().Changed("host") {
		return profile{}, errLocalHost
	}

	return p, nil
}

func configPath(home, file string) (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home, ".config")
	}

	// Resolve Stow links before atomically replacing the lockfile.
	path, err := filepath.EvalSymlinks(filepath.Join(dir, "devbox-bootstrap", file))
	if errors.Is(err, os.ErrNotExist) {
		// A fresh devbox can run the installer before stow-config.
		return filepath.Join(home, "scripts/config/common/.config/devbox-bootstrap", file), nil
	}

	if err != nil {
		return "", fmt.Errorf("locate %s: %w", file, err)
	}

	return path, nil
}

func loadProfile(home, name string, knownTools []string) (profile, error) {
	if !config.ValidName(name) {
		return profile{}, fmt.Errorf("%w: invalid name %q", errProfile, name)
	}

	path, err := configPath(home, name+".yaml")
	if err != nil {
		return profile{}, err
	}

	f, err := os.Open(path) // #nosec G304 -- Validated profile name in the user's configuration directory.
	if err != nil {
		return profile{}, fmt.Errorf("load %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	var p profile

	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)

	if err := decoder.Decode(&p); err != nil {
		return profile{}, fmt.Errorf("decode %s: %w", path, err)
	}

	if err := decoder.Decode(new(profile)); !errors.Is(err, io.EOF) {
		return profile{}, fmt.Errorf("%w: expected one YAML document in %s", errProfile, path)
	}

	if p.Mode != "local" && p.Mode != "remote" {
		return profile{}, fmt.Errorf("%w: expected mode local or remote in %s", errProfile, path)
	}

	if p.empty() {
		return profile{}, fmt.Errorf("%w: nothing selected in %s", errProfile, path)
	}

	for _, tool := range p.Tools {
		if !slices.Contains(knownTools, tool) {
			return profile{}, fmt.Errorf("%w: unknown tool %q in %s", errProfile, tool, path)
		}
	}

	for _, name := range p.Configs {
		if name == "bin" {
			return profile{}, fmt.Errorf("%w: use the top-level bin section instead of listing bin under configs in %s", errProfile, path)
		}

		if !config.ValidName(name) {
			return profile{}, fmt.Errorf("%w: invalid config name %q in %s", errProfile, name, path)
		}
	}

	for _, name := range p.Bin.Commands {
		if !config.ValidName(name) || strings.Contains(name, "...") {
			return profile{}, fmt.Errorf("%w: invalid command name %q in %s", errProfile, name, path)
		}
	}

	return p, nil
}
