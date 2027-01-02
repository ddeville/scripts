package worktree

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

var errMissingWorktree = errors.New("worktree is missing from the remote PATH. Install it with devbox-bootstrap")

// CreateOnHost prepares a new workspace without requiring an existing session.
func CreateOnHost(ctx context.Context, host, root string, options CreateOptions) (Info, string, error) {
	master, err := sshmux.ForSession(host, rand.Text())
	if err != nil {
		return Info{}, "", fmt.Errorf("prepare SSH: %w", err)
	}

	if err := master.Connect(ctx, os.Getenv("SSH_AUTH_SOCK")); err != nil {
		return Info{}, "", fmt.Errorf("start SSH: %w", err)
	}

	item, err := createRemoteWorktree(ctx, master, root, options)
	if err != nil || options.NoTmux {
		master.Stop(ctx)
		return item, "", err
	}

	target, _, err := remote.OpenWithMaster(ctx, master, item.Path, options.remoteSession())

	return sessionResult(item, target, err)
}

// CreateRemote borrows the source workspace's master only for the checkout.
// The new workspace opens its own connection.
func CreateRemote(ctx context.Context, master sshmux.Master, options CreateOptions) (Info, string, error) {
	item, err := createRemoteWorktree(ctx, master, "", options)
	if err != nil || options.NoTmux {
		return item, "", err
	}

	target, _, err := remote.Open(ctx, master.Host, item.Path, options.remoteSession())

	return sessionResult(item, target, err)
}

func (o CreateOptions) remoteSession() remote.Options {
	return remote.Options{Fork: &remote.ForkOptions{Thread: o.Fork}}
}

func sessionResult(item Info, target tmux.Session, err error) (Info, string, error) {
	if err != nil {
		return item, "", fmt.Errorf("worktree created at %s, but session setup failed: %w", item.Location(), err)
	}

	return item, target.ID, nil
}

func createRemoteWorktree(ctx context.Context, master sshmux.Master, root string, options CreateOptions) (Info, error) {
	args := []string{"create", "--no-tmux", "--json", "-C", options.Directory, "--base", options.Base}
	if root != "" {
		args = append(args, "--root", root)
	}

	args = append(args, "--", options.Name)

	var item Info
	if err := runRemote(ctx, master, nil, &item, args...); err != nil {
		return Info{}, fmt.Errorf("%s: %w", master.Host, err)
	}

	item.Host = master.Host

	return item, nil
}

// DiscoverRemote reads checkouts and Git status in one SSH channel.
// The picker matches them to sessions on the workstation.
func DiscoverRemote(ctx context.Context, master sshmux.Master) ([]Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var items []Info
	if err := runRemote(ctx, master, nil, &items, "list", "--no-tmux", "--json"); err != nil {
		return nil, err
	}

	for i := range items {
		items[i].Host = master.Host
	}

	return items, nil
}

// Release the source connection lock before remote.Open takes any workspace locks.
func runRemote(ctx context.Context, master sshmux.Master, input io.Reader, result any, args ...string) error {
	conn, err := lock.Connection(ctx, master)
	if err != nil {
		return fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	command := zmx.Command(`exec worktree "$@"`, args...)

	out, err := master.Output(ctx, command, input)
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 127 {
			return errMissingWorktree
		}

		return fmt.Errorf("SSH: %w", err)
	}

	if err := json.Unmarshal(out, result); err != nil {
		return fmt.Errorf("decode remote worktree output: %w", err)
	}

	return nil
}
