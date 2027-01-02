package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/ddeville/scripts/tools/internal/git"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

var (
	// ErrDirty prevents removing or implicitly copying uncommitted work.
	ErrDirty = errors.New("worktree has local changes")
	// ErrUnmergedDetached prevents discarding commits without a branch to keep.
	ErrUnmergedDetached = errors.New("detached HEAD has unmerged commits; create a branch before removing it")
	errInvalidName      = errors.New("worktree name must be a single directory name")
)

// CreateOptions selects the source checkout, committed base, and session setup.
type CreateOptions struct {
	Directory string
	Name      string
	Base      string
	Fork      string
	NoTmux    bool
}

func (o CreateOptions) branch() (string, error) {
	if o.Name == "" || o.Name == "." || o.Name == ".." || filepath.Base(o.Name) != o.Name {
		return "", errInvalidName
	}

	return "damien/cw/" + o.Name, nil
}

func createWorktree(ctx context.Context, root string, options CreateOptions) (Info, error) {
	branch, err := options.branch()
	if err != nil {
		return Info{}, err
	}

	source, main, err := git.Locate(ctx, options.Directory)
	if err != nil {
		return Info{}, fmt.Errorf("locate repository: %w", err)
	}

	base := options.Base
	if base == "" {
		state, statusErr := git.Status(ctx, source)
		if statusErr != nil {
			return Info{}, fmt.Errorf("check source worktree: %w", statusErr)
		}

		if state != "clean" {
			return Info{}, fmt.Errorf("%w; pass --base HEAD to leave changes in the source checkout", ErrDirty)
		}

		base = "HEAD"
	}

	commit, err := git.ResolveCommit(ctx, source, base)
	if err != nil {
		return Info{}, fmt.Errorf("resolve base commit: %w", err)
	}

	path, err := filepath.Abs(filepath.Join(root, filepath.Base(main), options.Name))
	if err != nil {
		return Info{}, fmt.Errorf("resolve worktree path: %w", err)
	}

	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return Info{}, fmt.Errorf("check worktree path: %w", err)
		}

		return Info{}, fmt.Errorf("%w: %s", os.ErrExist, path)
	}

	if err := git.AddWorktree(ctx, source, path, branch, commit); err != nil {
		return Info{}, fmt.Errorf("add worktree: %w", err)
	}

	return Info{Repo: filepath.Base(main), Name: options.Name, Path: canonical(path), Branch: branch}, nil
}

// Resolve accepts a managed name, repo/name, path, or the current checkout.
func Resolve(ctx context.Context, root, directory, target string) (Info, error) {
	if target == "" || target == "." {
		item, _, err := inspect(ctx, directory)
		return item, err
	}

	items, err := Discover(root)
	if err != nil {
		return Info{}, err
	}

	_, main, _ := git.Locate(ctx, directory)

	var matches []Info

	for _, item := range items {
		if target == item.Repo+"/"+item.Name {
			return item, nil
		}

		if target == item.Name {
			if main != "" && item.Repo == filepath.Base(main) {
				return item, nil
			}

			matches = append(matches, item)
		}
	}

	if len(matches) == 1 {
		return matches[0], nil
	}

	if len(matches) > 1 {
		return Info{}, fmt.Errorf("%w: %s matches several repositories; use repo/name or a path", os.ErrInvalid, target)
	}

	path := target
	if !filepath.IsAbs(path) {
		path = filepath.Join(directory, path)
	}

	item, _, err := inspect(ctx, path)

	return item, err
}

func inspect(ctx context.Context, path string) (Info, string, error) {
	source, main, err := git.Locate(ctx, path)
	if err != nil {
		return Info{}, "", fmt.Errorf("locate repository: %w", err)
	}

	if source == main {
		return Info{}, "", fmt.Errorf("%w: %s is the main checkout", git.ErrNotLinkedWorktree, source)
	}

	item, err := readCheckout(source)
	if err != nil {
		return Info{}, "", fmt.Errorf("%s: %w", source, err)
	}

	item.Repo, item.Name = filepath.Base(main), filepath.Base(source)

	return item, main, nil
}

// BranchAction is the policy for the checked-out branch after removal.
type BranchAction string

// ForceDelete is available only through an explicit wt remove invocation.
const (
	DeleteMerged BranchAction = "delete-merged"
	KeepBranch   BranchAction = "keep"
	ForceDelete  BranchAction = "force-delete"
)

// Removal records the checkout, branch, and sessions reviewed before deletion.
type Removal struct {
	Worktree   Info           `json:"worktree"`
	Branch     string         `json:"branch,omitempty"`
	KeptBranch string         `json:"kept_branch,omitempty"`
	Sessions   []tmux.Session `json:"sessions,omitempty"`
	Terminals  zmx.Terminals  `json:"terminals,omitempty"`
	MainPath   string         `json:"main_path"`
	Head       string         `json:"head"`

	remote     *remoteRemoval
	branchBase string
	action     BranchAction
}

// PlanRemoval checks a checkout on this machine and finds the sessions to close.
func PlanRemoval(ctx context.Context, item Info, action BranchAction) (Removal, error) {
	if item.Host != "" {
		return Removal{}, fmt.Errorf("%w: cannot remove %s locally", os.ErrInvalid, item.Location())
	}

	plan, err := planCheckoutRemoval(ctx, item.Path, action)
	if err != nil {
		return Removal{}, err
	}

	if err := plan.findSessions(ctx); err != nil {
		return Removal{}, err
	}

	return plan, nil
}

func planCheckoutRemoval(ctx context.Context, path string, action BranchAction) (Removal, error) {
	item, main, err := inspect(ctx, path)
	if err != nil {
		return Removal{}, err
	}

	state, err := git.Status(ctx, item.Path)
	if err != nil {
		return Removal{}, fmt.Errorf("check worktree status: %w", err)
	}

	if state != "clean" {
		return Removal{}, fmt.Errorf("%w: %s", ErrDirty, item.Path)
	}

	branch, err := git.CurrentBranch(ctx, item.Path)
	if err != nil {
		return Removal{}, fmt.Errorf("read branch: %w", err)
	}

	plan := Removal{Worktree: item, MainPath: main, Branch: branch, action: action}

	plan.Head, err = git.ResolveCommit(ctx, item.Path, "HEAD")
	if err != nil {
		return Removal{}, fmt.Errorf("read worktree HEAD: %w", err)
	}

	if branch == "" {
		if err := git.CheckMerged(ctx, main, plan.Head, "HEAD"); err != nil {
			return Removal{}, fmt.Errorf("%w: %w", ErrUnmergedDetached, err)
		}

		return plan, nil
	}

	switch action {
	case KeepBranch:
		plan.KeptBranch, plan.Branch = branch, ""
	case ForceDelete:
		return plan, nil
	case DeleteMerged:
		plan.branchBase, err = git.BranchDeletionBase(ctx, main, branch)
		if errors.Is(err, git.ErrNotMerged) {
			return Removal{}, fmt.Errorf("%w; use --branch=keep to retain it or --branch=force-delete to delete it", err)
		}

		if err != nil {
			return Removal{}, fmt.Errorf("check branch deletion: %w", err)
		}
	default:
		return Removal{}, fmt.Errorf("%w: unknown branch action %q", os.ErrInvalid, action)
	}

	return plan, nil
}

// Remove rechecks a removal plan before removing its checkout and resources.
func Remove(ctx context.Context, plan Removal) error {
	if plan.remote != nil {
		_, err := plan.remote.run(ctx, &plan)
		return err
	}

	current, err := PlanRemoval(ctx, plan.Worktree, plan.action)
	if err != nil {
		return err
	}

	return current.apply(ctx, plan)
}

func (current *Removal) apply(ctx context.Context, plan Removal) error {
	if current.Worktree.Path != plan.Worktree.Path || current.MainPath != plan.MainPath || current.Head != plan.Head ||
		current.Worktree.Branch != plan.Worktree.Branch || current.Branch != plan.Branch || current.KeptBranch != plan.KeptBranch ||
		!slices.Equal(current.Sessions, plan.Sessions) || !slices.Equal(current.Terminals, plan.Terminals) {
		return fmt.Errorf("%w: worktree or sessions changed; run remove again", os.ErrInvalid)
	}

	if err := git.RemoveWorktree(ctx, current.MainPath, current.Worktree.Path); err != nil {
		return fmt.Errorf("remove Git worktree: %w", err)
	}

	var cleanupErrors []error

	if current.Branch != "" {
		if err := git.DeleteBranch(ctx, current.MainPath, current.Branch, current.branchBase, current.action == ForceDelete); err != nil {
			cleanupErrors = append(cleanupErrors, err)
		}
	}

	for _, session := range current.Sessions {
		if err := tmux.KillSession(ctx, session.ID); err != nil {
			cleanupErrors = append(cleanupErrors, err)
		}
	}

	// Stopping the caller's terminal would hide any earlier cleanup error.
	if len(cleanupErrors) != 0 {
		return errors.Join(cleanupErrors...)
	}

	if err := current.Terminals.Close(ctx); err != nil {
		return fmt.Errorf("worktree removed but failed to close remote terminals: %w", err)
	}

	return nil
}
