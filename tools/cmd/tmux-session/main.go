// Command tmux-session opens a local or remote project in tmux.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/cmd/tmux-session/local"
	"github.com/ddeville/scripts/tools/internal/cli"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/tui"
)

func main() {
	os.Exit(cli.Execute(command()))
}

func command() *cobra.Command {
	var (
		name, host     string
		noSwitch, bare bool
	)

	cmd := &cobra.Command{
		Use:   "tmux-session <path>",
		Short: "Open a local or remote tmux session with repo, editor, and Codex windows by default",
		Example: `  tmux-session .
  tmux-session ~/src/project --name my-project
  tmux-session --no-switch . -n scratch
  tmux-session --host devbox work/api
  tmux-session -b .
  tmux-session --bare --host devbox .`,
		Args:          cobra.MaximumNArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				if err := cmd.Help(); err != nil {
					return fmt.Errorf("show help: %w", err)
				}

				return nil
			}

			if cmd.Flags().Changed("name") && name == "" {
				return fmt.Errorf("%w: session name cannot be empty", os.ErrInvalid)
			}

			var (
				target  tmux.Session
				created bool
				err     error
			)

			if cmd.Flags().Changed("host") {
				target, created, err = remote.Open(cmd.Context(), host, args[0], remote.Options{Name: name, Bare: bare})
			} else {
				target, created, err = local.Open(cmd.Context(), args[0], name, bare)
			}

			if err != nil {
				return fmt.Errorf("open session: %w", err)
			}

			action := "Reusing"
			if created {
				action = "Created"
			}

			cmd.Printf("%s tmux session: %s\nWorkdir: %s\n", action, tui.CleanLine(target.Name), tui.CleanLine(target.Path))

			if noSwitch {
				return nil
			}

			return tmux.SwitchSession(cmd.Context(), target.ID, "")
		},
	}
	cmd.SetOut(os.Stdout)
	cmd.Flags().StringVar(&host, "host", "", "SSH destination (relative paths start in the remote home directory)")
	cmd.Flags().StringVarP(&name, "name", "n", "", "open a named workspace for this directory (defaults to the directory name)")
	cmd.Flags().BoolVarP(&bare, "bare", "b", false, "start with just the default shell when creating a workspace")
	cmd.Flags().BoolVar(&noSwitch, "no-switch", false, "find or create the session without switching or attaching")

	return cmd
}
