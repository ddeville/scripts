// Package git inspects repositories and manages linked worktrees through Git.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Locate returns the enclosing checkout and its repository's main worktree.
func Locate(ctx context.Context, directory string) (root, main string, err error) {
	root, err = run(ctx, directory, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", err
	}

	output, err := run(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", "", err
	}

	first, _, _ := strings.Cut(output, "\x00")
	main = strings.TrimPrefix(first, "worktree ")

	return canonical(root), canonical(main), nil
}

// Runner executes Git in a directory, locally or on a remote host.
type Runner func(dir string, args ...string) (string, error)

// Local runs Git commands on this machine.
func Local(ctx context.Context) Runner {
	return func(dir string, args ...string) (string, error) {
		return run(ctx, dir, args...)
	}
}

// Dirty includes non-ignored untracked files.
func (git Runner) Dirty(path string) (bool, error) {
	output, err := git(path, "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	return output != "", err
}

// StatusShort returns Git's short status, including non-ignored untracked files.
func StatusShort(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	return run(ctx, path, "status", "--short", "--untracked-files=normal")
}

// ResolveCommit verifies a revision and returns its commit ID.
func ResolveCommit(ctx context.Context, path, ref string) (string, error) {
	return run(ctx, path, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

// ErrNotMerged means the branch cannot be deleted without losing unmerged commits.
var ErrNotMerged = errors.New("branch is not merged")

// CheckMerged checks that ref is reachable from base.
func (git Runner) CheckMerged(path, ref, base string) error {
	_, err := git(path, "merge-base", "--is-ancestor", ref, base)
	if exited(err, 1) {
		return fmt.Errorf("%w: %s", ErrNotMerged, strings.TrimPrefix(ref, "refs/heads/"))
	}

	return err
}

// BranchDeletionBase returns an alternate local base for branch -d when needed.
func (git Runner) BranchDeletionBase(path, branch string) (string, error) {
	ref := "refs/heads/" + branch

	upstream, err := git(path, "rev-parse", "--verify", "--end-of-options", branch+"@{upstream}")
	if err == nil {
		return "", git.CheckMerged(path, ref, upstream)
	}

	mergedErr := git.CheckMerged(path, ref, "HEAD")
	if !errors.Is(mergedErr, ErrNotMerged) {
		return "", mergedErr
	}

	// Git's -c option splits at the first '='.
	if strings.Contains(branch, "=") {
		return "", mergedErr
	}

	// Preserve an upstream configuration even when its ref is missing.
	_, err = git(path, "config", "--get", "branch."+branch+".merge")
	switch {
	case err == nil:
		return "", mergedErr
	case !exited(err, 1):
		return "", err
	}

	output, err := git(path, "for-each-ref", "--contains="+ref, "--format=%(refname)%09%(symref)", "refs/heads/")
	if err != nil {
		return "", err
	}

	for line := range strings.SplitSeq(output, "\n") {
		candidate, target, ok := strings.Cut(line, "\t")
		if ok && target == "" && candidate != ref {
			return candidate, nil
		}
	}

	return "", mergedErr
}

// DeleteBranch force-deletes a branch or checks it against the selected base.
func (git Runner) DeleteBranch(path, branch, base string, force bool) error {
	if force {
		_, err := git(path, "branch", "-D", "--", branch)
		return err
	}

	args := []string{"branch", "-d", "--", branch}

	if base != "" {
		args = append([]string{"-c", "branch." + branch + ".remote=.", "-c", "branch." + branch + ".merge=" + base}, args...)
	}

	_, err := git(path, args...)

	return err
}

func exited(err error, code int) bool {
	var exitErr *exec.ExitError

	return errors.As(err, &exitErr) && exitErr.ExitCode() == code
}

func run(ctx context.Context, path string, args ...string) (string, error) {
	command := append([]string{"--no-optional-locks", "-C", path}, args...)
	cmd := exec.CommandContext(ctx, "git", command...) // #nosec G204 -- Git is fixed; subcommands and paths are separate arguments, never shell source.
	cmd.WaitDelay = time.Second

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}

	return strings.TrimSuffix(string(output), "\n"), nil
}

func canonical(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}

	return filepath.Clean(path)
}
