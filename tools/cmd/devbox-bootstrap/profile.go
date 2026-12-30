package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/ddeville/scripts/tools/internal/devtools/config"
)

type profile struct {
	Mode    string   `yaml:"mode"`
	Tools   []string `yaml:"tools"`
	Configs []string `yaml:"configs"`
	Bin     bool     `yaml:"bin"`
}

func (p profile) empty() bool {
	return len(p.Tools) == 0 && len(p.Configs) == 0 && !p.Bin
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

func loadProfile(home, name string, knownTools []string) (profile, error) {
	if !config.ValidName(name) {
		return profile{}, fmt.Errorf("%w: invalid name %q", errProfile, name)
	}

	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home, ".config")
	}

	file := filepath.Join("devbox-bootstrap", name+".yaml")

	f, err := os.DirFS(dir).Open(file)
	if errors.Is(err, os.ErrNotExist) {
		// A fresh devbox can run the installer before stow-config.
		dir = filepath.Join(home, "scripts/config/common/.config")
		f, err = os.DirFS(dir).Open(file)
	}

	path := filepath.Join(dir, file)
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
			return profile{}, fmt.Errorf("%w: use bin: true instead of listing bin under configs in %s", errProfile, path)
		}

		if !config.ValidName(name) {
			return profile{}, fmt.Errorf("%w: invalid config name %q in %s", errProfile, name, path)
		}
	}

	return p, nil
}
