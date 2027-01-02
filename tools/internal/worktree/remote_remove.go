package worktree

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/git"
	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/sshmux"
)

// PlanRemoteRemoval pins the preview to the connection that inspected the checkout.
func PlanRemoteRemoval(ctx context.Context, master sshmux.Master, item Info, keepBranch bool) (Removal, error) {
	if item.Host == "" || item.Host != master.Host {
		return Removal{}, fmt.Errorf("%w: worktree and SSH host differ", os.ErrInvalid)
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	conn, err := lock.Connection(ctx, master)
	if err != nil {
		return Removal{}, fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	return planRemoval(ctx, item, keepBranch, false, &master)
}

func (plan Removal) removeRemote(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Take locks in the same order as workspace opens.
	host, err := lock.Host(ctx, plan.master.Host)
	if err != nil {
		return fmt.Errorf("lock workspace lookup: %w", err)
	}
	defer func() { _ = host.Close() }()

	conn, err := lock.Connection(ctx, *plan.master)
	if err != nil {
		return fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	return plan.remove(ctx)
}

func (plan Removal) git(ctx context.Context) git.Runner {
	if plan.master == nil {
		return git.Local(ctx)
	}

	return func(dir string, args ...string) (string, error) {
		command := shell.RemoteScript(`exec git --no-optional-locks -C "$@"`, append([]string{dir}, args...)...)

		out, err := plan.master.Output(ctx, command)
		if err != nil {
			return "", fmt.Errorf("git %s on %s: %w", args[0], plan.master.Host, err)
		}

		return strings.TrimSuffix(string(out), "\n"), nil
	}
}
