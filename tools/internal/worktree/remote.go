package worktree

import (
	"context"
	"fmt"
	"path"

	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/sshmux"
)

// CreateRemote checks out a branch on the source host, then opens its own
// workspace on the workstation. The checkout survives a failed session launch.
func CreateRemote(ctx context.Context, master sshmux.Master, options CreateOptions) (Info, string, error) {
	branch, err := options.branch()
	if err != nil {
		return Info{}, "", err
	}

	dir, err := remoteCheckout(ctx, master, options, branch)
	if err != nil {
		return Info{}, "", fmt.Errorf("create worktree on %s: %w", master.Host, err)
	}

	item := Info{Repo: path.Base(path.Dir(dir)), Name: options.Name, Path: dir, Branch: branch}
	if options.NoTmux {
		return item, "", nil
	}

	session, _, err := remote.Open(ctx, master.Host, dir, remote.Options{Fork: &remote.ForkOptions{Thread: options.Fork}})
	if err != nil {
		return item, "", fmt.Errorf("worktree created at %s:%s, but session setup failed: %w", master.Host, dir, err)
	}

	return item, session.ID, nil
}

// Keep Git and path resolution on the devbox in a single management channel.
// Release the source connection lock before remote.Open takes any workspace locks.
func remoteCheckout(ctx context.Context, master sshmux.Master, options CreateOptions, branch string) (string, error) {
	const script = `unset CDPATH
case "$1" in
    '~') source=$HOME ;;
    '~/'*) source=$HOME/${1#*/} ;;
    *) source=$1 ;;
esac
root=${GIT_SRC_WORKTREE_DIR:-$HOME/src/worktrees}
cd -P -- "$source"
base=$2
if [ -z "$base" ]; then
    status=$(git --no-optional-locks status --porcelain --untracked-files=normal)
    [ -z "$status" ] || { echo 'Source has local changes. Set an explicit base such as HEAD.' >&2; exit 1; }
    base=HEAD
fi
commit=$(git rev-parse --verify --end-of-options "$base^{commit}")
main=$(git worktree list --porcelain | sed -n '1s/^worktree //p')
dir=$root/${main##*/}/$3
if [ -e "$dir" ] || [ -L "$dir" ]; then
    echo "Worktree path already exists: $dir" >&2
    exit 1
fi
git worktree add --no-track -b "$4" -- "$dir" "$commit" >&2
cd -P -- "$dir"
printf '%s\000' "$PWD"`

	conn, err := lock.Connection(ctx, master)
	if err != nil {
		return "", fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	channel, err := master.OpenControl(ctx, shell.RemoteScript(script, options.Directory, options.Base, options.Name, branch))
	if err != nil {
		return "", fmt.Errorf("open management channel: %w", err)
	}
	defer func() { _ = channel.Close() }()

	dir, err := channel.Read()
	if err != nil {
		return "", fmt.Errorf("read checkout path: %w", err)
	}

	return dir, nil
}
