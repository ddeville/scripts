package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotLinkedWorktree means the path is not a linked Git checkout.
var ErrNotLinkedWorktree = errors.New("not a linked worktree")

// Head identifies the checked-out branch or detached commit.
type Head struct{ Branch, Commit string }

// Display names the branch or identifies a detached commit.
func (h Head) Display() string {
	if h.Branch != "" {
		return h.Branch
	}

	return "detached " + h.Commit[:min(8, len(h.Commit))]
}

// OpenWorktreeMetadata opens the linked worktree's private Git directory.
func OpenWorktreeMetadata(path string) (*os.Root, error) {
	checkout, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("open worktree directory: %w", err)
	}
	defer func() { _ = checkout.Close() }()

	data, err := checkout.ReadFile(".git")
	if err != nil {
		return nil, fmt.Errorf("read worktree metadata: %w", err)
	}

	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return nil, ErrNotLinkedWorktree
	}

	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(path, gitdir)
	}

	metadata, err := os.OpenRoot(gitdir)
	if err != nil {
		return nil, fmt.Errorf("open Git metadata directory: %w", err)
	}

	if _, err := metadata.Stat("commondir"); err != nil {
		_ = metadata.Close()
		return nil, fmt.Errorf("read linked repository: %w", err)
	}

	return metadata, nil
}

// ReadHEAD reads HEAD from an open worktree metadata directory.
func ReadHEAD(metadata *os.Root) (Head, error) {
	data, err := metadata.ReadFile("HEAD")
	if err != nil {
		return Head{}, fmt.Errorf("read worktree HEAD: %w", err)
	}

	head := strings.TrimSpace(string(data))
	if branch, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return Head{Branch: branch}, nil
	}

	return Head{Commit: head}, nil
}

// AddWorktree creates a linked checkout; an empty branch creates a detached HEAD.
func AddWorktree(ctx context.Context, repository, path, branch, base string) error {
	args := []string{"worktree", "add"}
	if branch == "" {
		args = append(args, "--detach")
	} else {
		if _, err := run(ctx, repository, "check-ref-format", "--branch", branch); err != nil {
			return err
		}

		args = append(args, "--no-track", "-b", branch)
	}

	_, err := run(ctx, repository, append(args, "--", path, base)...)

	return err
}

// LinkedWorktree reads the main checkout, branch and commit from a single
// Git listing. Only an exact match after the main checkout can be removed.
func (git Runner) LinkedWorktree(path string) (string, Head, error) {
	list, err := git(path, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", Head{}, err
	}

	first, linked, _ := strings.Cut(list, "\x00\x00")
	main, _, _ := strings.Cut(first, "\x00")

	for entry := range strings.SplitSeq(linked, "\x00\x00") {
		dir, fields, _ := strings.Cut(entry, "\x00")
		if dir != "worktree "+path {
			continue
		}

		var head Head

		for field := range strings.SplitSeq(fields, "\x00") {
			if commit, ok := strings.CutPrefix(field, "HEAD "); ok {
				head.Commit = commit
			} else if branch, ok := strings.CutPrefix(field, "branch refs/heads/"); ok {
				head.Branch = branch
			}
		}

		if head.Commit != "" {
			return strings.TrimPrefix(main, "worktree "), head, nil
		}
	}

	return "", Head{}, fmt.Errorf("%w: %s", ErrNotLinkedWorktree, path)
}

// RemoveWorktree removes a clean linked checkout using Git's safety checks.
func (git Runner) RemoveWorktree(repository, path string) error {
	_, err := git(repository, "worktree", "remove", "--", path)
	return err
}
