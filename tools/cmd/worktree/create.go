package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/internal/cli"
	"github.com/ddeville/scripts/tools/internal/session/bridge"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/worktree"
)

var (
	errThread = errors.New("--fork=current requires CODEX_THREAD_ID from a running Codex session")
	errFork   = errors.New("--fork cannot be used with --no-tmux")
)

func createCommand(options *settings) *cobra.Command {
	var (
		host, base, fork         string
		noTmux, noSwitch, asJSON bool
	)

	cmd := &cobra.Command{
		Use:     "create <name>",
		Aliases: []string{"new"},
		Short:   "Create a worktree and open its tmux session",
		Example: `  wt create --base master --fork=current my-feature
  wt create --host devbox -C src/project --base master my-feature`,
		Args: cli.ExactArgs("worktree name"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("fork") && noTmux {
				return errFork
			}

			if cmd.Flags().Changed("fork") && fork == "" {
				return fmt.Errorf("%w: --fork needs 'current' or a thread ID", os.ErrInvalid)
			}

			thread := fork
			if thread == "current" {
				thread = os.Getenv("CODEX_THREAD_ID")
				if thread == "" {
					return errThread
				}
			}

			onHost := cmd.Flags().Changed("host")
			bridged := !onHost && !noTmux && bridge.Configured()
			request := worktree.CreateOptions{
				Directory: options.directory, Name: args[0], Base: base, Fork: thread, NoTmux: noTmux || bridged,
			}

			var (
				item worktree.Info
				id   string
				err  error
			)

			if onHost {
				item, id, err = worktree.CreateOnHost(cmd.Context(), host, options.root, request)
			} else {
				item, id, err = worktree.Create(cmd.Context(), options.root, request)
			}

			if err != nil {
				return fmt.Errorf("create workspace: %w", err)
			}

			if bridged {
				id, err = openOnWorkstation(cmd.Context(), item.Path, &thread, !noSwitch && !asJSON)
				if err != nil {
					return fmt.Errorf("worktree created at %s, but session setup failed: %w", item.Path, err)
				}
			}

			if asJSON {
				item.Session.ID = id
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(item); err != nil {
					return fmt.Errorf("write worktree: %w", err)
				}

				return nil
			}

			cmd.Printf("Created worktree: %s\nBranch: %s\n", display(item.Location()), display(item.Branch))

			if noTmux || noSwitch || bridged {
				return nil
			}

			return tmux.SwitchSession(cmd.Context(), id, "")
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&host, "host", "", "SSH destination with worktree installed (relative -C and --root paths start in the remote home directory)")
	flags.StringVarP(&options.directory, "directory", "C", options.directory, "source repository or current worktree")
	flags.StringVar(&base, "base", "", "base ref. If omitted, use HEAD and require a clean source checkout")
	flags.StringVar(&fork, "fork", "", "Codex thread on the target host (current reads CODEX_THREAD_ID). Omit to open the picker")
	flags.BoolVar(&noTmux, "no-tmux", false, "create only the Git worktree and branch")
	flags.BoolVar(&noSwitch, "no-switch", false, "prepare the tmux session without switching or attaching")
	flags.BoolVar(&asJSON, "json", false, "output structured worktree data without switching sessions")

	return cmd
}
