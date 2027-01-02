package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ddeville/scripts/tools/internal/git"
	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/sshmux"
)

// A management command has no pane bridge. Supply the workstation's lookup
// directly and include the reviewed plan only on confirmation.
type removalRequest struct {
	Prefixes []string `json:"terminal_prefixes"`
	Approved *Removal `json:"approved,omitempty"`
}

type removalReply struct {
	Plan    *Removal `json:"plan,omitempty"`
	Blocked string   `json:"blocked,omitempty"`
}

func (r removalReply) write(out io.Writer) error {
	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write removal reply: %w", err)
	}

	return nil
}

// Preserve the picker's actionable errors. Detached HEAD can wrap ErrNotMerged.
var removalBlocks = []struct {
	code string
	err  error
}{
	{"dirty", ErrDirty},
	{"unmerged_detached", ErrUnmergedDetached},
	{"unmerged", git.ErrNotMerged},
}

// ServeRemoval handles one picker request on the devbox. Only a fresh plan
// computed here may supply the targets for deletion.
func ServeRemoval(ctx context.Context, item Info, keep, confirm bool, in io.Reader, out io.Writer) error {
	var request removalRequest
	if err := json.NewDecoder(in).Decode(&request); err != nil {
		return fmt.Errorf("read removal request: %w", err)
	}

	if len(request.Prefixes) == 0 || confirm != (request.Approved != nil) {
		return fmt.Errorf("%w: expected workspace prefixes and a reviewed plan only with --yes", os.ErrInvalid)
	}

	plan, err := planRemoval(ctx, item, keep, false, request.Prefixes)
	if err != nil {
		for _, block := range removalBlocks {
			if errors.Is(err, block.err) {
				return removalReply{Blocked: block.code}.write(out)
			}
		}

		return err
	}

	if confirm {
		if err := plan.apply(ctx, *request.Approved); err != nil {
			return err
		}
	}

	return removalReply{Plan: &plan}.write(out)
}

// PlanRemoteRemoval pins confirmation to the same master without reserving
// an SSH channel while the user reviews the plan.
func PlanRemoteRemoval(ctx context.Context, master sshmux.Master, item Info, keep bool) (Removal, error) {
	plan, err := remoteRemoval(ctx, master, item, keep, nil)
	if err != nil {
		return Removal{}, err
	}

	plan.master = &master
	plan.Worktree.Host = master.Host

	return plan, nil
}

func remoteRemoval(ctx context.Context, master sshmux.Master, item Info, keep bool, approved *Removal) (Removal, error) {
	if item.Host == "" || item.Host != master.Host {
		return Removal{}, fmt.Errorf("%w: worktree and SSH host differ", os.ErrInvalid)
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := []string{"remove", "--json"}
	if approved == nil {
		args = append(args, "--dry-run")
	} else {
		// Serialize with workspace opens, in the same host-before-connection order.
		host, err := lock.Host(ctx, master.Host)
		if err != nil {
			return Removal{}, fmt.Errorf("lock workspace lookup: %w", err)
		}
		defer func() { _ = host.Close() }()

		args = append(args, "--yes")
	}

	if keep {
		args = append(args, "--branch=keep")
	}

	prefixes, err := remote.TerminalPrefixes(ctx, item.Host, item.Path)
	if err != nil {
		return Removal{}, fmt.Errorf("look up workspace: %w", err)
	}

	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(removalRequest{Prefixes: prefixes, Approved: approved}); err != nil {
		return Removal{}, fmt.Errorf("encode removal request: %w", err)
	}

	var reply removalReply
	if err := runRemote(ctx, master, &input, &reply, append(args, "--", item.Path)...); err != nil {
		return Removal{}, fmt.Errorf("remove on %s: %w", master.Host, err)
	}

	for _, block := range removalBlocks {
		if reply.Blocked == block.code {
			return Removal{}, block.err
		}
	}

	if reply.Plan == nil || reply.Plan.Worktree.Path != item.Path {
		return Removal{}, fmt.Errorf("%w: expected a linked worktree at %s", os.ErrInvalid, item.Path)
	}

	return *reply.Plan, nil
}
