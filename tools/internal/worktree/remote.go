package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/ddeville/scripts/tools/internal/git"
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

// A picker request runs outside the pane bridge, so the workstation supplies
// the matching terminal prefixes on both preview and confirmation.
type removalRequest struct {
	Prefixes []string `json:"terminal_prefixes"`
	Approved *Removal `json:"approved,omitempty"`
}

type removalReply struct {
	Plan    *Removal `json:"plan,omitempty"`
	Blocked string   `json:"blocked,omitempty"`
}

func (reply removalReply) write(out io.Writer) error {
	if err := json.NewEncoder(out).Encode(reply); err != nil {
		return fmt.Errorf("write removal reply: %w", err)
	}

	return nil
}

// The picker offers different actions for these refusals. Check detached HEAD
// first because that error can wrap ErrNotMerged.
var removalBlocks = []struct {
	code string
	err  error
}{
	{"dirty", ErrDirty},
	{"unmerged_detached", ErrUnmergedDetached},
	{"unmerged", git.ErrNotMerged},
}

// ServeRemoval handles a picker request on the devbox. Only the freshly
// computed plan supplies deletion targets, even when the user has confirmed.
func ServeRemoval(ctx context.Context, path string, keep, confirm bool, in io.Reader, out io.Writer) error {
	var req removalRequest
	if err := json.NewDecoder(in).Decode(&req); err != nil {
		return fmt.Errorf("read removal request: %w", err)
	}

	if len(req.Prefixes) == 0 || confirm != (req.Approved != nil) {
		return fmt.Errorf("%w: expected workspace prefixes and a reviewed plan only with --yes", os.ErrInvalid)
	}

	plan, err := planRemoval(ctx, path, keep, false, req.Prefixes)
	if err != nil {
		for _, block := range removalBlocks {
			if errors.Is(err, block.err) {
				return removalReply{Blocked: block.code}.write(out)
			}
		}

		return err
	}

	if confirm {
		if err := plan.apply(ctx, *req.Approved); err != nil {
			return err
		}
	}

	return removalReply{Plan: &plan}.write(out)
}

type remoteRemoval struct {
	master sshmux.Master
	path   string
	keep   bool
}

// PlanRemoteRemoval pins confirmation to the same checkout and SSH master
// without reserving a channel while the user reviews the plan.
func PlanRemoteRemoval(ctx context.Context, master sshmux.Master, item Info, keep bool) (Removal, error) {
	if item.Host == "" || item.Host != master.Host {
		return Removal{}, fmt.Errorf("%w: worktree and SSH host differ", os.ErrInvalid)
	}

	r := remoteRemoval{master: master, path: item.Path, keep: keep}

	return r.run(ctx, nil)
}

func (r *remoteRemoval) run(ctx context.Context, approved *Removal) (Removal, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := []string{"remove", "--json"}
	if approved == nil {
		args = append(args, "--dry-run")
	} else {
		// Serialize with workspace opens, in the same host-before-connection order.
		host, err := lock.Host(ctx, r.master.Host)
		if err != nil {
			return Removal{}, fmt.Errorf("lock workspace lookup: %w", err)
		}
		defer func() { _ = host.Close() }()

		args = append(args, "--yes")
	}

	if r.keep {
		args = append(args, "--branch=keep")
	}

	prefixes, err := remote.TerminalPrefixes(ctx, r.master.Host, r.path)
	if err != nil {
		return Removal{}, fmt.Errorf("look up workspace: %w", err)
	}

	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(removalRequest{Prefixes: prefixes, Approved: approved}); err != nil {
		return Removal{}, fmt.Errorf("encode removal request: %w", err)
	}

	var reply removalReply
	if err := runRemote(ctx, r.master, &input, &reply, append(args, "--", r.path)...); err != nil {
		return Removal{}, fmt.Errorf("remove on %s: %w", r.master.Host, err)
	}

	for _, block := range removalBlocks {
		if reply.Blocked == block.code {
			return Removal{}, block.err
		}
	}

	if reply.Plan == nil || reply.Plan.Worktree.Path != r.path {
		return Removal{}, fmt.Errorf("%w: expected a linked worktree at %s", os.ErrInvalid, r.path)
	}

	reply.Plan.remote = r
	reply.Plan.Worktree.Host = r.master.Host

	return *reply.Plan, nil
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
