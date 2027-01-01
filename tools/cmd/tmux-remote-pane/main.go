// Command tmux-remote-pane manages SSH-backed panes on the workstation.
package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/internal/cli"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/tui"
)

func main() {
	os.Exit(cli.Execute(command()))
}

func command() *cobra.Command {
	root := &cobra.Command{
		Use:           "tmux-remote-pane",
		Short:         "Manage remote terminals for tmux",
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	var reply string

	attach := &cobra.Command{
		Use:   "attach ROLE_OR_TERMINAL [-- PROGRAM [ARG...]]",
		Short: "Start a remote terminal or reattach to an existing one",
		Args:  cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			code, err := remote.AttachPane(cmd.Context(), args[0], reply, args[1:]...)
			if err != nil {
				cmd.PrintErrln(tui.CleanLine(err.Error()))
			}

			// The pane-died hook uses SSH status 255 to trigger recovery.
			os.Exit(code)
		},
	}
	attach.Flags().StringVar(&reply, "reply", "", "Unix socket for the startup result")

	root.AddCommand(attach,
		&cobra.Command{
			Use:   "reconnect HOST CONNECTION",
			Short: "Recover interrupted panes on an SSH connection",
			Args:  cli.ExactArgs("host", "connection ID"),
			RunE: func(cmd *cobra.Command, args []string) error {
				return remote.Reconnect(cmd.Context(), args[0], args[1])
			},
		},
		&cobra.Command{
			Use:   "close TARGET",
			Short: "End the remote terminals in a tmux pane or window",
			Args:  cli.ExactArgs("pane or window ID"),
			RunE: func(cmd *cobra.Command, args []string) error {
				return remote.ClosePanes(cmd.Context(), args[0])
			},
		},
	)

	return root
}
