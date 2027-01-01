// Command tmux-remote-pane manages SSH-backed panes on the workstation.
package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/internal/cli"
	"github.com/ddeville/scripts/tools/internal/session/remote"
)

func main() {
	os.Exit(cli.Execute(command()))
}

func command() *cobra.Command {
	var reply string

	cmd := &cobra.Command{
		Use:           "tmux-remote-pane ROLE_OR_TERMINAL [-- PROGRAM [ARG...]]",
		Short:         "Run a persistent remote terminal in a tmux pane",
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return remote.AttachPane(cmd.Context(), args[0], reply, args[1:]...)
		},
	}

	cmd.Flags().StringVar(&reply, "reply", "", "Unix socket for the startup result")

	return cmd
}
