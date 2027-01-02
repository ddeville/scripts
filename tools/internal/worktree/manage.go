package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ddeville/scripts/tools/internal/git"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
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
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		dirty, statusErr := git.Local(check).Dirty(source)
		if statusErr != nil {
			return Info{}, fmt.Errorf("check source worktree: %w", statusErr)
		}

		if dirty {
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
		return inspect(ctx, directory)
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

	return inspect(ctx, path)
}

func inspect(ctx context.Context, path string) (Info, error) {
	source, main, err := git.Locate(ctx, path)
	if err != nil {
		return Info{}, fmt.Errorf("locate repository: %w", err)
	}

	if source == main {
		return Info{}, fmt.Errorf("%w: %s is the main checkout", git.ErrNotLinkedWorktree, source)
	}

	item, err := readCheckout(source)
	if err != nil {
		return Info{}, fmt.Errorf("%s: %w", source, err)
	}

	item.Repo, item.Name = filepath.Base(main), filepath.Base(source)

	return item, nil
}

// Removal records the checkout, branch, and sessions reviewed before deletion.
type Removal struct {
	Worktree   Info
	Branch     string
	KeptBranch string
	Sessions   []tmux.Session
	Terminals  []string
	MainPath   string

	head        git.Head
	branchBase  string
	forceBranch bool
	master      *sshmux.Master
}

// PlanRemoval checks that a worktree is clean and its commits will be preserved.
func PlanRemoval(ctx context.Context, item Info, keepBranch bool) (Removal, error) {
	return PlanRemovalWithBranchOptions(ctx, item, keepBranch, false)
}

// PlanRemovalWithBranchOptions can skip the merge check for a named branch.
func PlanRemovalWithBranchOptions(ctx context.Context, item Info, keepBranch, forceBranch bool) (Removal, error) {
	if item.Host != "" {
		return Removal{}, fmt.Errorf("%w: remote removal requires an SSH connection", os.ErrInvalid)
	}

	return planRemoval(ctx, item, keepBranch, forceBranch, nil)
}

func planRemoval(ctx context.Context, item Info, keepBranch, forceBranch bool, master *sshmux.Master) (Removal, error) {
	plan := Removal{Worktree: item, forceBranch: forceBranch, master: master}
	repo := plan.git(ctx)

	main, head, err := repo.LinkedWorktree(item.Path)
	if err != nil {
		return Removal{}, fmt.Errorf("inspect worktree: %w", err)
	}

	dirty, err := repo.Dirty(item.Path)
	if err != nil {
		return Removal{}, fmt.Errorf("check worktree status: %w", err)
	}

	if dirty {
		return Removal{}, fmt.Errorf("%w: %s", ErrDirty, item.Path)
	}

	plan.MainPath, plan.head = main, head
	plan.Worktree.Branch = head.Display()

	switch {
	case head.Branch == "":
		if err := repo.CheckMerged(main, head.Commit, "HEAD"); err != nil {
			return Removal{}, fmt.Errorf("%w: %w", ErrUnmergedDetached, err)
		}
	case keepBranch:
		plan.KeptBranch = head.Branch
	default:
		plan.Branch = head.Branch
	}

	if plan.Branch != "" && !forceBranch {
		plan.branchBase, err = repo.BranchDeletionBase(main, plan.Branch)
		if errors.Is(err, git.ErrNotMerged) {
			return Removal{}, fmt.Errorf("%w; use --branch=keep to retain it or --branch=force-delete to delete it", err)
		}

		if err != nil {
			return Removal{}, fmt.Errorf("check branch deletion: %w", err)
		}
	}

	if master != nil {
		plan.Sessions, plan.Terminals, err = remote.WorkspaceTerminals(ctx, *master, item.Path)
		if err != nil {
			return Removal{}, fmt.Errorf("inspect remote terminals: %w", err)
		}

		return plan, nil
	}

	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return Removal{}, fmt.Errorf("list sessions: %w", err)
	}

	for _, session := range sessions {
		if session.Remote == "" && session.Path == item.Path {
			plan.Sessions = append(plan.Sessions, session)
		}
	}

	return plan, nil
}

// Remove rechecks a removal plan before removing its checkout and resources.
func Remove(ctx context.Context, plan Removal) error {
	if plan.master != nil {
		return plan.removeRemote(ctx)
	}

	return plan.remove(ctx)
}

func (plan Removal) remove(ctx context.Context) error {
	current, err := planRemoval(ctx, plan.Worktree, plan.KeptBranch != "", plan.forceBranch, plan.master)
	if err != nil {
		return err
	}

	if current.head != plan.head || current.MainPath != plan.MainPath {
		return fmt.Errorf("%w: worktree changed; run remove again", os.ErrInvalid)
	}

	if !slices.Equal(current.Sessions, plan.Sessions) || !slices.Equal(current.Terminals, plan.Terminals) {
		return fmt.Errorf("%w: worktree sessions changed; run remove again", os.ErrInvalid)
	}

	repo := current.git(ctx)
	if err := repo.RemoveWorktree(current.MainPath, current.Worktree.Path); err != nil {
		return fmt.Errorf("remove Git worktree: %w", err)
	}

	var cleanupErr error
	if current.Branch != "" {
		cleanupErr = repo.DeleteBranch(current.MainPath, current.Branch, current.branchBase, current.forceBranch)
	}

	if plan.master != nil {
		cleanupErr = errors.Join(cleanupErr, remote.CloseTerminals(ctx, *plan.master, plan.Terminals))
	} else {
		for _, session := range current.Sessions {
			cleanupErr = errors.Join(cleanupErr, tmux.KillSession(ctx, session.ID))
		}
	}

	if cleanupErr != nil {
		return fmt.Errorf("removed %s, but cleanup failed: %w", plan.Worktree.Location(), cleanupErr)
	}

	return nil
}
