// Command devbox-bootstrap manages tools and configurations on Linux development machines.
package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/internal/cli"
	"github.com/ddeville/scripts/tools/internal/devtools/arch"
	"github.com/ddeville/scripts/tools/internal/devtools/config"
	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
	"github.com/ddeville/scripts/tools/internal/devtools/config/stow"
	"github.com/ddeville/scripts/tools/internal/devtools/remote"
	"github.com/ddeville/scripts/tools/internal/devtools/tool"
	"github.com/ddeville/scripts/tools/internal/tui"
)

func main() {
	os.Exit(cli.Execute(command()))
}

func command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "devbox-bootstrap",
		Short: "Manage core Linux tools and profile configurations",
		Example: `  devbox-bootstrap lock
  devbox-bootstrap lock codex fish
  devbox-bootstrap install --profile local
  devbox-bootstrap install --profile remote --host devbox
  devbox-bootstrap check nvim codex`,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.SetOut(os.Stdout)

	variants := tool.Variants()
	names := slices.Sorted(maps.Keys(variants))
	cmd.AddCommand(
		lockCommand(names, variants),
		packageCommand("check", "Check installed tools against the lockfile and verify configurations", names, options{check: true}),
		packageCommand("install", "Install locked tools and apply profile configurations", names, options{}),
	)

	return cmd
}

var errIncomplete = errors.New("some installations need attention")

type options struct {
	profile, host string
	check         bool
}

func packageCommand(name, description string, names []string, opts options) *cobra.Command {
	cmd := &cobra.Command{
		Use:       name + " [tool...]",
		Short:     description,
		Long:      description + ". Without a profile or tool names, select all tools.\n\nTools: " + strings.Join(names, ", "),
		ValidArgs: names,
		Args:      cobra.OnlyValidArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find home: %w", err)
			}

			p, err := opts.selection(cmd, home, args)
			if err != nil {
				return err
			}

			if p.Mode == "remote" {
				return remote.Run(cmd.Context(), home, opts.host, func(c *remote.Client, target arch.Names) error {
					i := installer{home: home, remote: c}
					return i.runProfile(cmd, target, p, opts)
				})
			}

			if runtime.GOOS != "linux" {
				return fmt.Errorf("%w: local installation requires Linux", os.ErrInvalid)
			}

			cpu, err := arch.Parse(runtime.GOARCH)
			if err != nil {
				return fmt.Errorf("detect architecture: %w", err)
			}

			i := installer{home: home}

			return i.runProfile(cmd, cpu, p, opts)
		},
	}
	cmd.Flags().StringVar(&opts.profile, "profile", "", "select mode, tools, configs and bin from devbox-bootstrap/<name>.yaml in the config directory")
	cmd.Flags().StringVar(&opts.host, "host", "", "SSH destination (required for remote profiles)")

	return cmd
}

func (i *installer) runProfile(cmd *cobra.Command, target arch.Names, p profile, opts options) error {
	ctx := cmd.Context()

	type task struct {
		name string
		run  func() (string, error)
	}

	var tasks []task

	if p.empty() || len(p.Tools) > 0 {
		lock, err := readLock(i.home)
		if err != nil {
			return err
		}

		for _, t := range tool.Catalog(target) {
			if !p.empty() && !slices.Contains(p.Tools, t.Name) {
				continue
			}

			release, ok := lock.tools[t.Name]
			if !ok {
				return fmt.Errorf("%w: %s has no pin for %s, run devbox-bootstrap lock", os.ErrNotExist, lock.path, t.Name)
			}

			pin, err := release.Receipt(t)
			if err != nil {
				return fmt.Errorf("%s: invalid pin for %w", lock.path, err)
			}

			tasks = append(tasks, task{t.Name, func() (string, error) { return i.runTool(ctx, t, pin, opts) }})
		}
	}

	var (
		sources []stow.Source
		configs map[stow.Source]bundle.Files
	)

	addConfig := func(name string, spec config.Spec, collect bool) {
		source := spec.Source()
		if collect {
			sources = append(sources, source)
		}

		tasks = append(tasks, task{name, func() (string, error) {
			return i.runConfig(ctx, spec, configs[source], opts)
		}})
	}

	for index, name := range p.Configs {
		if !slices.Contains(p.Configs[:index], name) {
			addConfig(name+"-config", config.Named(name), true)
		}
	}

	if p.Bin.selected() {
		addConfig("bin", config.Bin(), p.Bin.Scripts)
	}

	if !opts.check {
		var err error

		configs, err = stow.Collect(ctx, i.home, sources)
		if err != nil {
			return fmt.Errorf("prepare configurations: %w", err)
		}

		if len(p.Bin.Commands) > 0 {
			source := config.Bin().Source()

			configs[source], err = p.Bin.addCommands(ctx, i.home, target.Go, configs[source])
			if err != nil {
				return err
			}
		}
	}

	var result error

	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("interrupted: %w", err)
		}

		status, err := task.run()
		if errors.Is(err, remote.ErrStream) {
			return fmt.Errorf("%s: %w", task.name, err)
		}

		if err != nil {
			cmd.PrintErrf("%-8s %s\n", task.name, tui.CleanLine(err.Error()))

			result = errIncomplete

			continue
		}

		cmd.Printf("%-8s %s\n", task.name, status)
	}

	return result
}
