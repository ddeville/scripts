// Command codex-remote connects the local Codex TUI to a remote Codex daemon over SSH.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ddeville/scripts/tools/internal/cli"
	"github.com/ddeville/scripts/tools/internal/codex/remote"
	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

func main() {
	var status int

	cmd := &cobra.Command{
		Use:   "codex-remote <host> [codex-args...]",
		Short: "Connect the local Codex TUI to a remote host over SSH",
		Long: `Run the local Codex TUI against the host's Codex daemon over SSH.
Arguments after the host are passed to Codex. Relative --cd paths start
in the remote home directory. Codex must be installed on both machines.`,
		Example: `  codex-remote devbox --cd src/project
  codex-remote devbox resume
  codex-remote devbox resume <thread-id>`,
		Args:          cobra.MinimumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error

			status, err = run(cmd.Context(), args[0], args[1:])

			return err
		},
	}
	cmd.Flags().SetInterspersed(false)

	if code := cli.Execute(cmd); code != 0 {
		os.Exit(code)
	}

	os.Exit(status)
}

func run(ctx context.Context, host string, args []string) (int, error) {
	if _, err := exec.LookPath("codex"); err != nil {
		return 1, fmt.Errorf("find local Codex: %w", err)
	}

	master, err := sshmux.ForSession(host, remote.ConnectionID)
	if err != nil {
		return 1, fmt.Errorf("resolve SSH host: %w", err)
	}

	// Give each TUI its own socket in the master's private directory.
	socket := filepath.Join(filepath.Dir(master.Socket), "codex-"+rand.Text()[:16])

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return 1, fmt.Errorf("listen for Codex: %w", err)
	}

	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGHUP)

	var proxy sync.WaitGroup
	defer proxy.Wait()
	defer cancel()
	defer func() { _ = listener.Close() }()

	// Report startup failures before giving the terminal to the TUI.
	if err := prepare(ctx, master); err != nil {
		return 1, err
	}

	proxy.Go(func() { serve(ctx, master, listener) })

	clearHost := tmux.MarkCurrentPane(ctx, remote.HostOption, host)
	defer clearHost()

	args = append([]string{"--remote", "unix://" + socket}, args...)
	client := exec.CommandContext(ctx, "codex", args...) // #nosec G204 -- Forward the user's Codex arguments verbatim, without a shell.
	client.Stdin, client.Stdout, client.Stderr = os.Stdin, os.Stdout, os.Stderr
	client.Cancel = func() error { return client.Process.Signal(syscall.SIGTERM) }
	client.WaitDelay = 3 * time.Second

	if err := client.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode(), nil
		}

		return 1, fmt.Errorf("start local Codex: %w", err)
	}

	return 0, nil
}

// Serialize startup, then release the lock before opening a long-lived proxy.
func prepare(ctx context.Context, master sshmux.Master) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	file, err := lock.Connection(ctx, master)
	if err != nil {
		return fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = file.Close() }()

	if err := master.Connect(ctx, os.Getenv("SSH_AUTH_SOCK")); err != nil {
		return fmt.Errorf("connect to %s: %w", master.Host, err)
	}

	if err := master.Run(ctx, shell.RemoteScript("exec codex app-server daemon start"), nil); err != nil {
		return fmt.Errorf("start Codex on %s: %w", master.Host, err)
	}

	return nil
}

// Keep the socket stable across SSH disconnects. The TUI retries the same
// address and owns restoring its thread, including any in-progress turn.
func serve(ctx context.Context, master sshmux.Master, listener *net.UnixListener) {
	for reconnect := false; ; reconnect = true {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return
		}

		socket, err := conn.File()
		_ = conn.Close()

		if err != nil {
			continue
		}

		if !reconnect || prepare(ctx, master) == nil {
			_ = master.Run(ctx, shell.RemoteScript("exec codex app-server proxy"), socket)
		}

		_ = socket.Close()
	}
}
