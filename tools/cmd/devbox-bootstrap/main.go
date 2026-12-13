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
	"github.com/ddeville/scripts/tools/internal/tui"
)

func main() {
	os.Exit(cli.Execute(command()))
}

func command() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "devbox-bootstrap",
		Short:         "Manage core Linux tools in ~/.local/bin",
		Example:       "  devbox-bootstrap check\n  devbox-bootstrap install\n  devbox-bootstrap update nvim codex",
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

func toolCommand(name, description string, opts options) *cobra.Command {
	tools, catalogErr := devtools.Catalog(runtime.GOARCH)

	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}

	cmd := &cobra.Command{
		Use:       name + " [tool...]",
		Short:     description,
		Long:      description + ". With no arguments, select all tools.\n\nTools: " + strings.Join(names, ", "),
		ValidArgs: names,
		Args:      cobra.OnlyValidArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if catalogErr != nil {
				return fmt.Errorf("load tool catalog: %w", catalogErr)
			}

			local, err := newLocal()
			if err != nil {
				return fmt.Errorf("initialize installer: %w", err)
			}

			var result error

			for _, tool := range tools {
				if len(args) != 0 && !slices.Contains(args, tool.Name) {
					continue
				}

				if err := cmd.Context().Err(); err != nil {
					return fmt.Errorf("interrupted: %w", err)
				}

				status, err := local.run(cmd.Context(), tool, opts)
				if err != nil {
					cmd.PrintErrf("%-8s %s\n", tool.Name, tui.CleanLine(err.Error()))

					result = errIncomplete

					continue
				}

				cmd.Printf("%-8s %s\n", tool.Name, status)
			}

			return result
		},
	}
	if name == "install" {
		cmd.Flags().BoolVar(&opts.offline, "offline", false, "use only previously verified downloads in the local cache")
	}

	return cmd
}
