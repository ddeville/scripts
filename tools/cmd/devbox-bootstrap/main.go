// Command devbox-bootstrap manages tools and configurations on Linux development machines.
package main

import (
	"errors"
	"fmt"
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
		Example: `  devbox-bootstrap install --profile local
  devbox-bootstrap install --profile remote --host devbox
  devbox-bootstrap check nvim codex
  devbox-bootstrap update`,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.SetOut(os.Stdout)
	cmd.AddCommand(
		packageCommand("check", "Check installed tools and configurations without contacting GitHub", options{check: true}),
		packageCommand("install", "Install or repair tools and apply profile configurations", options{}),
		packageCommand("update", "Update tools to stable releases and apply profile configurations", options{update: true}),
	)

	return cmd
}

var errIncomplete = errors.New("some installations need attention")

type options struct {
	profile, host          string
	check, update, offline bool
}

func packageCommand(name, description string, opts options) *cobra.Command {
	cpu, archErr := arch.Parse(runtime.GOARCH)
	tools := tool.Catalog(cpu)

	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}

	selection := "Without a profile or tool names, select all tools."

	if opts.update {
		selection = "Without a profile or tool names, update only tools managed by devbox-bootstrap."
	}

	cmd := &cobra.Command{
		Use:       name + " [tool...]",
		Short:     description,
		Long:      description + ". " + selection + "\n\nTools: " + strings.Join(names, ", "),
		ValidArgs: names,
		Args:      cobra.OnlyValidArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if archErr != nil {
				return fmt.Errorf("detect architecture: %w", archErr)
			}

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
					return i.runProfile(cmd, tool.Catalog(target), p, opts)
				})
			}

			if runtime.GOOS != "linux" {
				return fmt.Errorf("%w: local installation requires Linux", os.ErrInvalid)
			}

			i := installer{home: home}

			return i.runProfile(cmd, tools, p, opts)
		},
	}
	cmd.Flags().StringVar(&opts.profile, "profile", "", "select mode, tools and configs from devbox-bootstrap/<name>.yaml in the config directory")
	cmd.Flags().StringVar(&opts.host, "host", "", "SSH destination (required for remote profiles)")

	if name == "install" {
		cmd.Flags().BoolVar(&opts.offline, "offline", false, "use only previously verified downloads in the local cache")
	}

	return cmd
}

func (i *installer) runProfile(cmd *cobra.Command, tools []tool.Spec, p profile, opts options) error {
	names := p.Tools
	if len(names) == 0 && len(p.Configs) == 0 && opts.update {
		names = i.managedTools(tools)
		if len(names) == 0 {
			cmd.Println("No managed tools to update.")
			return nil
		}
	}

	ctx := cmd.Context()

	type task struct {
		name string
		run  func() (string, error)
	}

	var tasks []task

	allTools := len(names) == 0 && len(p.Configs) == 0
	for _, t := range tools {
		if allTools || slices.Contains(names, t.Name) {
			tasks = append(tasks, task{t.Name, func() (string, error) { return i.runTool(ctx, t, opts) }})
		}
	}

	var (
		sources []stow.Source
		configs map[stow.Source]bundle.Files
	)

	for _, spec := range config.Catalog() {
		if slices.Contains(p.Configs, spec.Name) {
			source := spec.Source()
			sources = append(sources, source)
			tasks = append(tasks, task{spec.Name + "-config", func() (string, error) {
				return i.runConfig(ctx, spec, configs[source], opts)
			}})
		}
	}

	if len(sources) > 0 && !opts.check {
		var err error

		configs, err = stow.Collect(ctx, i.home, sources)
		if err != nil {
			return fmt.Errorf("prepare configurations: %w", err)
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
