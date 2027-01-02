package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/internal/session/bridge"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/worktree"
)

func listCommand(options *settings) *cobra.Command {
	var asJSON, noTmux bool

	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List managed worktrees, Git state, and tmux sessions",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			items, err := worktree.List(cmd.Context(), options.root)
			if err != nil {
				return fmt.Errorf("list worktrees: %w", err)
			}

			if !noTmux {
				sessions, err := tmux.ListSessions(cmd.Context())
				if err != nil {
					return fmt.Errorf("list sessions: %w", err)
				}

				for i := range items {
					items[i].Session = worktree.MatchSession(items[i], sessions)
				}
			}

			if asJSON {
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(items); err != nil {
					return fmt.Errorf("write worktrees: %w", err)
				}

				return nil
			}

			output := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			if _, err := fmt.Fprintln(output, "REPO\tWORKTREE\tBRANCH\tGIT\tTMUX SESSION\tPATH"); err != nil {
				return fmt.Errorf("write headings: %w", err)
			}

			for _, item := range items {
				if _, err := fmt.Fprintf(output, "%s\t%s\t%s\t%s\t%s\t%s\n", display(item.Repo), display(item.Name),
					display(item.Branch), item.Status, display(item.Session.Name), display(item.Path)); err != nil {
					return fmt.Errorf("write worktree: %w", err)
				}
			}

			if err := output.Flush(); err != nil {
				return fmt.Errorf("write worktree list: %w", err)
			}

			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output structured worktree data")
	cmd.Flags().BoolVar(&noTmux, "no-tmux", false, "skip tmux session discovery")

	return cmd
}

func openCommand(options *settings) *cobra.Command {
	var noSwitch bool

	cmd := &cobra.Command{
		Use:   "open [name|repo/name|path]",
		Short: "Switch to a worktree's tmux session, creating it if missing",
		Long: `Open a worktree's tmux session, creating it if missing.
With no target, use the current worktree.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			item, err := worktree.Resolve(cmd.Context(), options.root, options.directory, target(args))
			if err != nil {
				return fmt.Errorf("resolve worktree: %w", err)
			}

			if bridge.Configured() {
				_, err := openOnWorkstation(cmd.Context(), item.Path, nil, !noSwitch)
				return err
			}

			id, err := worktree.Open(cmd.Context(), item)
			if err != nil {
				return fmt.Errorf("open session: %w", err)
			}

			if noSwitch {
				return nil
			}

			return tmux.SwitchSession(cmd.Context(), id, "")
		},
	}
	cmd.Flags().StringVarP(&options.directory, "directory", "C", options.directory, "source repository or current worktree")
	cmd.Flags().BoolVar(&noSwitch, "no-switch", false, "prepare the tmux session without switching or attaching")

	return cmd
}

func openOnWorkstation(ctx context.Context, path string, fork *string, switchClient bool) (string, error) {
	client, err := bridge.Dial(ctx)
	if err != nil {
		return "", fmt.Errorf("contact workstation: %w", err)
	}
	defer func() { _ = client.Close() }()

	reply, err := client.OpenWorkspace(ctx, &bridge.OpenWorkspaceRequest{
		Path: path, ForkThreadId: fork, SwitchClient: switchClient,
	})
	if err != nil {
		return "", fmt.Errorf("open workstation session: %w", err)
	}

	return reply.GetSessionId(), nil
}

func target(args []string) string {
	if len(args) == 0 {
		return ""
	}

	return args[0]
}

func display(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}

		return r
	}, value)
}
