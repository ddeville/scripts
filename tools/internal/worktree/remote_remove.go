package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"time"

	"github.com/ddeville/scripts/tools/internal/git"
	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/sshmux"
)

// RemovalReport is one line from worktree remove --json. A preview
// describes the plan or the reason it is blocked. A subsequent result
// says whether the checkout was removed, even if branch cleanup failed.
type RemovalReport struct {
	Plan    *Removal `json:"plan,omitempty"`
	Blocked string   `json:"blocked,omitempty"`
	Removed bool     `json:"removed"`
}

// Check detached HEAD first because its error can wrap ErrNotMerged.
var removalBlocks = []struct {
	code string
	err  error
}{
	{"dirty", ErrDirty},
	{"unmerged_detached", ErrUnmergedDetached},
	{"unmerged", git.ErrNotMerged},
}

// RemovalPreview preserves actionable refusals across the CLI boundary.
func RemovalPreview(plan Removal, err error) RemovalReport {
	if err == nil {
		return RemovalReport{Plan: &plan}
	}

	for _, block := range removalBlocks {
		if errors.Is(err, block.err) {
			return RemovalReport{Blocked: block.code}
		}
	}

	return RemovalReport{Blocked: "error"}
}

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

	plan, err := requestRemoval(ctx, master, item.Path, keepBranch, nil)
	if err != nil {
		return Removal{}, err
	}

	plan.master, plan.Worktree.Host = &master, master.Host

	plan.Sessions, plan.Terminals, err = remote.WorkspaceTerminals(ctx, master, item.Path)
	if err != nil {
		return Removal{}, fmt.Errorf("inspect remote terminals: %w", err)
	}

	return plan, nil
}

func (plan Removal) removeRemote(ctx context.Context) error {
	master := *plan.master

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Serialize with workspace opens, using the same host-before-connection order.
	host, err := lock.Host(ctx, master.Host)
	if err != nil {
		return fmt.Errorf("lock workspace lookup: %w", err)
	}
	defer func() { _ = host.Close() }()

	conn, err := lock.Connection(ctx, master)
	if err != nil {
		return fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	sessions, terminals, err := remote.WorkspaceTerminals(ctx, master, plan.Worktree.Path)
	if err != nil {
		return fmt.Errorf("inspect remote terminals: %w", err)
	}

	if !slices.Equal(sessions, plan.Sessions) || !slices.Equal(terminals, plan.Terminals) {
		return fmt.Errorf("%w: worktree sessions changed; run remove again", os.ErrInvalid)
	}

	_, err = requestRemoval(ctx, master, plan.Worktree.Path, plan.KeptBranch != "", &plan)
	if err != nil && !errors.Is(err, ErrCleanup) {
		return err
	}

	if closeErr := remote.CloseTerminals(ctx, master, terminals); closeErr != nil {
		return errors.Join(err, fmt.Errorf("%w: %s: %w", ErrCleanup, plan.Worktree.Location(), closeErr))
	}

	return err
}

// No SSH channel stays open while the picker waits for the user. Reply to
// the CLI's fresh prompt only if it still describes the reviewed checkout.
func requestRemoval(ctx context.Context, master sshmux.Master, path string, keep bool, approved *Removal) (Removal, error) {
	args := []string{"remove", "--no-tmux", "--json"}
	if approved == nil {
		args = append(args, "--dry-run")
	}

	if keep {
		args = append(args, "--branch=keep")
	}

	command := shell.RemoteScript(`exec worktree "$@"`, append(args, "--", path)...)

	var preview, result RemovalReport

	err := master.RunStream(ctx, command, func(stream net.Conn) error {
		decoder := json.NewDecoder(stream)
		if err := decoder.Decode(&preview); err != nil {
			return fmt.Errorf("read removal preview: %w", err)
		}

		if preview.Plan == nil || preview.Plan.Worktree.Path != path {
			return fmt.Errorf("%w: expected a linked worktree at %s", os.ErrInvalid, path)
		}

		if approved == nil {
			return nil
		}

		if !approved.sameCheckout(*preview.Plan) {
			return fmt.Errorf("%w: worktree changed; run remove again", os.ErrInvalid)
		}

		if _, err := io.WriteString(stream, "y\n"); err != nil {
			return fmt.Errorf("confirm removal: %w", err)
		}

		if err := decoder.Decode(&result); err != nil {
			return fmt.Errorf("read removal result: %w", err)
		}

		if !result.Removed {
			return fmt.Errorf("%w: worktree was not removed", os.ErrInvalid)
		}

		return nil
	})
	if err != nil {
		for _, block := range removalBlocks {
			if preview.Blocked == block.code {
				return Removal{}, block.err
			}
		}

		if result.Removed {
			return Removal{}, fmt.Errorf("%w: %w", ErrCleanup, err)
		}

		return Removal{}, fmt.Errorf("remove on %s: %w", master.Host, err)
	}

	return *preview.Plan, nil
}
