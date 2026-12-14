// Command devbox-bootstrap installs the core Linux tools used on development machines.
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
	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/download"
	"github.com/ddeville/scripts/tools/internal/devtools/remote"
	"github.com/ddeville/scripts/tools/internal/tui"
)

func main() {
	os.Exit(cli.Execute(command()))
}

func command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "devbox-bootstrap",
		Short: "Manage core Linux tools in ~/.local/bin",
		Example: `  devbox-bootstrap install --profile local
  devbox-bootstrap install --profile remote --host devbox
  devbox-bootstrap check nvim codex
  devbox-bootstrap update`,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.SetOut(os.Stdout)
	cmd.AddCommand(
		toolCommand("check", "Check installed tools without contacting GitHub", options{check: true}),
		toolCommand("install", "Install missing tools and repair broken installations", options{}),
		toolCommand("update", "Install the latest stable releases", options{update: true}),
	)

	return cmd
}

var errIncomplete = errors.New("some tools need attention")

type options struct {
	profile, host          string
	check, update, offline bool
}

func toolCommand(name, description string, opts options) *cobra.Command {
	tools, catalogErr := devtools.Catalog(runtime.GOARCH)

	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}

	selection := "With no arguments, select the entire catalog."

	if opts.update {
		selection = "With no arguments, update only tools managed by devbox-bootstrap."
	}

	cmd := &cobra.Command{
		Use:       name + " [tool...]",
		Short:     description,
		Long:      description + ". " + selection + "\n\nTools: " + strings.Join(names, ", "),
		ValidArgs: names,
		Args:      cobra.OnlyValidArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if catalogErr != nil {
				return fmt.Errorf("load tool catalog: %w", catalogErr)
			}

			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find home: %w", err)
			}

			p, err := opts.selection(cmd, home, args)
			if err != nil {
				return err
			}

			d, err := download.New()
			if err != nil {
				return fmt.Errorf("initialize downloads: %w", err)
			}

			if p.Mode == "remote" {
				return remote.Run(cmd.Context(), home, opts.host, func(c *remote.Client, catalog []devtools.Tool) error {
					i := installer{remote: c, downloads: d}
					return i.runTools(cmd, catalog, p.Tools, opts)
				})
			}

			if runtime.GOOS != "linux" {
				return fmt.Errorf("%w: local installation requires Linux", os.ErrInvalid)
			}

			i := installer{home: home, downloads: d}

			return i.runTools(cmd, tools, p.Tools, opts)
		},
	}
	cmd.Flags().StringVar(&opts.profile, "profile", "", "select mode and tools from devbox-bootstrap/<name>.yaml in the config directory")
	cmd.Flags().StringVar(&opts.host, "host", "", "SSH destination (required for remote profiles)")

	if name == "install" {
		cmd.Flags().BoolVar(&opts.offline, "offline", false, "use only previously verified downloads in the local cache")
	}

	return cmd
}

func (i *installer) runTools(cmd *cobra.Command, tools []devtools.Tool, names []string, opts options) error {
	if len(names) == 0 && opts.update {
		names = i.managedTools(tools)
		if len(names) == 0 {
			cmd.Println("No managed tools to update.")
			return nil
		}
	}

	var result error

	for _, tool := range tools {
		if len(names) > 0 && !slices.Contains(names, tool.Name) {
			continue
		}

		if err := cmd.Context().Err(); err != nil {
			return fmt.Errorf("interrupted: %w", err)
		}

		status, err := i.run(cmd.Context(), tool, opts)
		if errors.Is(err, remote.ErrStream) {
			return fmt.Errorf("%s: %w", tool.Name, err)
		}

		if err != nil {
			cmd.PrintErrf("%-8s %s\n", tool.Name, tui.CleanLine(err.Error()))

			result = errIncomplete

			continue
		}

		cmd.Printf("%-8s %s\n", tool.Name, status)
	}

	return result
}
