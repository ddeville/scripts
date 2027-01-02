//nolint:paralleltest // Fixtures isolate Git configuration and tmux through process environment variables.
package worktree_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ddeville/scripts/tools/internal/git"
	"github.com/ddeville/scripts/tools/internal/git/testgit"
	"github.com/ddeville/scripts/tools/internal/session/bridge"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/worktree"
)

func remoteCLI(t *testing.T) sshmux.Master {
	t.Helper()

	// Run the actual remote command against Git, with a separate checkout root.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	build := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(dir, ".local/bin/worktree"), "../../cmd/worktree") // #nosec G204 -- Fixed package built into the test's private directory.
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build remote worktree: %v\n%s", err, out)
	}

	const ssh = `#!/bin/sh
while [ "$#" -gt 1 ]; do shift; done
exec sh -c "$1"
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o700); err != nil { // #nosec G306 -- Private executable test fixture.
		t.Fatal(err)
	}

	// No running terminals in this checkout. Never call the user's zmx.
	const zmx = "#!/bin/sh\n[ \"$1\" = list ]\n"
	if err := os.WriteFile(filepath.Join(dir, ".local/bin/zmx"), []byte(zmx), 0o700); err != nil { // #nosec G306 -- Private executable test fixture.
		t.Fatal(err)
	}

	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_SRC_WORKTREE_DIR", "~/devbox trees")

	return sshmux.Master{Host: "devbox", Socket: filepath.Join(dir, "master")}
}

func TestRemoteCreateFromDirtyWorktree(t *testing.T) {
	main, source := worktreeFixture(t, false)
	testgit.Run(t, source, "commit", "--allow-empty", "-m", "Topic only")

	if err := os.WriteFile(filepath.Join(source, "draft"), []byte("in progress"), 0o600); err != nil {
		t.Fatal(err)
	}

	master := remoteCLI(t)
	options := worktree.CreateOptions{Directory: source, Name: "side", Base: "main", NoTmux: true}

	item, err := worktree.CreateRemote(t.Context(), master, options)
	if err != nil {
		t.Fatal(err)
	}

	if item.Path != filepath.Join(os.Getenv("HOME"), "devbox trees", filepath.Base(main), "side") {
		t.Fatalf("checkout grouped under the wrong repository: %s", item.Path)
	}

	want := testgit.Run(t, main, "rev-parse", "HEAD")
	if got := testgit.Run(t, item.Path, "rev-parse", "HEAD"); got != want {
		t.Fatalf("new checkout at %s, want main at %s", got, want)
	}

	if testgit.Run(t, source, "status", "--porcelain") != "?? draft" {
		t.Fatal("uncommitted changes must stay in the source checkout")
	}

	// The picker needs both the note and the file list from the remote checkout.
	const note = "follow up\nwith details"
	if err := worktree.SetNote(item.Path, note); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(item.Path, "untracked"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	items, err := worktree.DiscoverRemote(t.Context(), master)
	if err != nil {
		t.Fatal(err)
	}

	if len(items) != 1 || items[0].Location() != "devbox:"+item.Path || items[0].Branch != item.Branch ||
		items[0].Note != note || items[0].Status != "dirty" || items[0].Changes != "?? untracked" {
		t.Fatalf("unexpected remote checkout: %+v", items)
	}
}

func TestRemoteRemovalRequiresFreshApproval(t *testing.T) {
	main, path := worktreeFixture(t, false)
	master := remoteCLI(t)
	item := worktree.Info{Host: master.Host, Path: path}

	testgit.Run(t, path, "commit", "--allow-empty", "-m", "Unmerged work")

	if _, err := worktree.PlanRemoteRemoval(t.Context(), master, item, worktree.DeleteMerged); !errors.Is(err, git.ErrNotMerged) {
		t.Fatalf("picker must offer to keep the branch: %v", err)
	}

	keep := func() worktree.Removal {
		t.Helper()

		plan, err := worktree.PlanRemoteRemoval(t.Context(), master, item, worktree.KeepBranch)
		if err != nil {
			t.Fatal(err)
		}

		return plan
	}

	preview := keep()

	testgit.Run(t, path, "commit", "--allow-empty", "-m", "New work during confirmation")
	head := testgit.Run(t, path, "rev-parse", "HEAD")

	if err := worktree.Remove(t.Context(), preview); err == nil {
		t.Fatal("the devbox accepted approval for an earlier HEAD")
	}

	if err := worktree.Remove(t.Context(), keep()); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || testgit.Run(t, main, "rev-parse", "topic") != head {
		t.Fatal("expected only the checkout to be removed and the new commit to remain on topic")
	}
}

func TestRemovalRechecksWorktree(t *testing.T) {
	t.Run("untracked file", func(t *testing.T) {
		_, path := worktreeFixture(t, false)
		plan := planRemoval(t, path)
		file := filepath.Join(path, "work.txt")

		if err := os.WriteFile(file, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}

		expectRefusal(t, plan, worktree.ErrDirty)

		data, err := os.ReadFile(file) // #nosec G304 -- Reads only this test's temporary worktree.
		if err != nil || string(data) != "keep me" {
			t.Fatalf("refused removal changed local work: %q, %v", data, err)
		}

		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}

		expectRemoval(t, plan)
	})

	t.Run("new unmerged commit", func(t *testing.T) {
		_, path := worktreeFixture(t, false)
		plan := planRemoval(t, path)
		testgit.Run(t, path, "commit", "--allow-empty", "-m", "Unmerged work")
		expectRefusal(t, plan, git.ErrNotMerged)
	})

	t.Run("base moved", func(t *testing.T) {
		main, path := worktreeFixture(t, false)
		testgit.Run(t, path, "commit", "--allow-empty", "-m", "Shared commit")
		testgit.Run(t, main, "branch", "base", "topic")

		plan := planRemoval(t, path)
		testgit.Run(t, main, "branch", "-f", "base", "main")
		expectRefusal(t, plan, git.ErrNotMerged)
	})
}

func TestRemovalPreservesSharedCommit(t *testing.T) {
	main, path := worktreeFixture(t, false)
	testgit.Run(t, path, "commit", "--allow-empty", "-m", "Shared commit")
	testgit.Run(t, main, "branch", "base", "topic")
	commit := testgit.Run(t, path, "rev-parse", "HEAD")

	expectRemoval(t, planRemoval(t, path))

	if got := testgit.Run(t, main, "rev-parse", "refs/heads/base"); got != commit {
		t.Fatalf("base = %s, want %s", got, commit)
	}
}

func TestRemovalRequiresForceForUnmergedBranch(t *testing.T) {
	_, path := worktreeFixture(t, false)
	testgit.Run(t, path, "commit", "--allow-empty", "-m", "Unmerged work")
	item := worktree.Info{Path: path}

	if _, err := worktree.PlanRemoval(t.Context(), item, worktree.DeleteMerged); !errors.Is(err, git.ErrNotMerged) {
		t.Fatalf("unmerged branch without force: %v", err)
	}

	plan, err := worktree.PlanRemoval(t.Context(), item, worktree.ForceDelete)
	if err != nil {
		t.Fatal(err)
	}

	expectRemoval(t, plan)
}

func planRemoval(t *testing.T, path string) worktree.Removal {
	t.Helper()

	plan, err := worktree.PlanRemoval(t.Context(), worktree.Info{Path: path}, worktree.DeleteMerged)
	if err != nil {
		t.Fatal(err)
	}

	return plan
}

func expectRefusal(t *testing.T, plan worktree.Removal, want error) {
	t.Helper()

	commit := testgit.Run(t, plan.Worktree.Path, "rev-parse", "HEAD")
	if err := worktree.Remove(t.Context(), plan); !errors.Is(err, want) {
		t.Fatalf("Remove() = %v, want %v", err, want)
	}

	if got := testgit.Run(t, plan.Worktree.Path, "rev-parse", "refs/heads/topic"); got != commit {
		t.Fatalf("refused removal changed the branch: got %s, want %s", got, commit)
	}
}

func expectRemoval(t *testing.T, plan worktree.Removal) {
	t.Helper()

	if err := worktree.Remove(t.Context(), plan); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(plan.Worktree.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed checkout still exists: %v", err)
	}

	if branches := testgit.Run(t, plan.MainPath, "branch", "--list", "topic"); branches != "" {
		t.Fatalf("removed branch still exists: %s", branches)
	}
}

func TestRemovalPreservesUnmergedDetachedCommit(t *testing.T) {
	_, path := worktreeFixture(t, true)

	plan := planRemoval(t, path)

	testgit.Run(t, path, "commit", "--allow-empty", "-m", "Unmerged detached work")
	commit := testgit.Run(t, path, "rev-parse", "HEAD")

	for _, action := range []worktree.BranchAction{worktree.DeleteMerged, worktree.KeepBranch, worktree.ForceDelete} {
		if _, err := worktree.PlanRemoval(t.Context(), worktree.Info{Path: path}, action); !errors.Is(err, worktree.ErrUnmergedDetached) {
			t.Fatalf("unmerged detached checkout (%s): %v", action, err)
		}
	}

	if err := worktree.Remove(t.Context(), plan); !errors.Is(err, worktree.ErrUnmergedDetached) {
		t.Fatalf("removal using the earlier plan = %v, want refusal", err)
	}

	if got := testgit.Run(t, path, "rev-parse", "HEAD"); got != commit {
		t.Fatalf("refused removal changed detached HEAD: got %s, want %s", got, commit)
	}
}

func worktreeFixture(t *testing.T, detached bool) (string, string) {
	t.Helper()

	testgit.Isolate(t)
	t.Setenv(bridge.SocketEnv, "")
	t.Setenv("GIT_AUTHOR_NAME", "Worktree test")
	t.Setenv("GIT_AUTHOR_EMAIL", "worktree@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Worktree test")
	t.Setenv("GIT_COMMITTER_EMAIL", "worktree@example.invalid")

	root := t.TempDir()

	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}

	// Only session discovery is expected; never operate on the user's tmux server.
	const tmuxFixture = `#!/bin/sh
[ "$1" = -u ] && [ "$2" = list-sessions ] || exit 99
printf '$1\tremote\t\tdevbox\t%s\n' "$FIXTURE_CHECKOUT"
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(tmuxFixture), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private temporary directory.
		t.Fatal(err)
	}

	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	main, path := filepath.Join(root, "main"), filepath.Join(root, "checkout")
	t.Setenv("FIXTURE_CHECKOUT", path)
	testgit.Run(t, root, "init", "--template=", "--initial-branch=main", main)
	testgit.Run(t, main, "commit", "--allow-empty", "-m", "Initial commit")

	if detached {
		testgit.Run(t, main, "worktree", "add", "--detach", path, "HEAD")
	} else {
		testgit.Run(t, main, "worktree", "add", "-b", "topic", path)
	}

	return main, path
}
