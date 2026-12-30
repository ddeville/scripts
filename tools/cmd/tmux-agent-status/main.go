// Command tmux-agent-status navigates agents and manages worktrees in one tmux TUI.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/daemon"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/ui"
	"github.com/ddeville/scripts/tools/internal/cli"
	"github.com/ddeville/scripts/tools/internal/worktree"
)

var errInvalidInterval = errors.New("interval must be a positive number of seconds")

func main() {
	os.Exit(cli.Execute(command()))
}

func command() *cobra.Command {
	root := &cobra.Command{
		Use:           "tmux-agent-status",
		Short:         "Navigate agents and worktrees in the current tmux server",
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	options := ui.Options{}

	var initialArea string

	picker := &cobra.Command{
		Use:   "tui",
		Short: "Open the Agents and Worktrees areas",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options.Area = ui.Area(initialArea)
			if options.Area != ui.AgentsArea && options.Area != ui.WorktreesArea {
				return fmt.Errorf("%w: --area must be agents or worktrees", os.ErrInvalid)
			}

			var err error

			options.Root, err = filepath.Abs(options.Root)
			if err != nil {
				return fmt.Errorf("resolve worktree directory: %w", err)
			}

			options.Directory, err = filepath.Abs(options.Directory)
			if err != nil {
				return fmt.Errorf("resolve source directory: %w", err)
			}

			return ui.Run(cmd.Context(), options)
		},
	}
	picker.Flags().StringVar(&initialArea, "area", "agents", "initial area: agents or worktrees")
	picker.Flags().StringVar(&options.Client, "client", "", "tmux client to switch")
	picker.Flags().StringVar(&options.Pane, "pane", os.Getenv("TMUX_PANE"), "originating tmux pane and default conversation")
	picker.Flags().StringVar(&options.Root, "root", worktree.DefaultRoot(), "directory containing repo/worktree folders")
	picker.Flags().StringVarP(&options.Directory, "directory", "C", ".", "initial source repository or worktree")

	var (
		watch            bool
		seconds          float64
		output, detailID string
	)

	status := &cobra.Command{
		Use:   "status",
		Short: "Output agent status as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			interval := time.Duration(seconds * float64(time.Second))
			if interval <= 0 {
				return errInvalidInterval
			}

			return runStatus(cmd.Context(), watch, interval, output, detailID)
		},
	}
	status.Flags().BoolVar(&watch, "watch", false, "stream status snapshots")
	status.Flags().Float64Var(&seconds, "interval", 2, "seconds between snapshots")
	status.Flags().StringVar(&output, "output", "", "atomically write JSON to this file")
	status.Flags().StringVar(&detailID, "detail", "", "read a conversation's recent activity")
	status.MarkFlagsMutuallyExclusive("watch", "detail")

	open := &cobra.Command{
		Use:   "open THREAD_ID",
		Short: "Open an agent in the only attached tmux client",
		Args:  cli.ExactArgs("thread ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return openThread(cmd.Context(), args[0])
		},
	}
	reload := &cobra.Command{
		Use:   "reload",
		Short: "Start the monitor or reload tmux-agent-status/config.yaml",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return daemon.Reload(cmd.Context())
		},
	}
	serve := &cobra.Command{
		Use:    "serve SERVER",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return daemon.Serve(cmd.Context(), args[0])
		},
	}
	root.AddCommand(picker, status, open, reload, serve)

	return root
}
