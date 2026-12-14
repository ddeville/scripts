package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/ddeville/scripts/tools/internal/devtools/config"
)

type profile struct {
	Mode    string   `yaml:"mode"`
	Tools   []string `yaml:"tools"`
	Configs []string `yaml:"configs"`
}

var (
	errProfile       = errors.New("invalid devbox profile")
	errSelection     = errors.New("choose either --profile or individual tool names")
	errNeedHost      = errors.New("remote profiles require --host")
	errLocalHost     = errors.New("--host requires a remote profile")
	validProfileName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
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
	if !validProfileName.MatchString(name) {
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

	if len(p.Tools) == 0 && len(p.Configs) == 0 {
		return profile{}, fmt.Errorf("%w: no tools or configs in %s", errProfile, path)
	}

	for _, tool := range p.Tools {
		if !slices.Contains(knownTools, tool) {
			return profile{}, fmt.Errorf("%w: unknown tool %q in %s", errProfile, tool, path)
		}
	}

	configs := config.Catalog()
	for _, name := range p.Configs {
		if !slices.ContainsFunc(configs, func(s config.Spec) bool { return s.Name == name }) {
			return profile{}, fmt.Errorf("%w: unknown config %q in %s", errProfile, name, path)
		}
	}

	return p, nil
}
