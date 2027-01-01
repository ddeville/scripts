package worktree

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path"
	"time"

	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/sshmux"
)

// CreateOnHost prepares a new workspace without requiring an existing session.
func CreateOnHost(ctx context.Context, host, root string, options CreateOptions) (Info, string, error) {
	master, err := sshmux.ForSession(host, rand.Text())
	if err != nil {
		return Info{}, "", fmt.Errorf("prepare SSH: %w", err)
	}

	if err := master.Connect(ctx, os.Getenv("SSH_AUTH_SOCK")); err != nil {
		return Info{}, "", fmt.Errorf("start SSH: %w", err)
	}

	item, id, err := createRemote(ctx, master, root, options, remote.Options{InitialConnection: master.ID})
	if options.NoTmux || item.Path == "" {
		master.Stop(ctx)
	}

	return item, id, err
}

// CreateRemote checks out a branch on the source host, then opens its own
// workspace on the workstation. The checkout survives a failed session launch.
func CreateRemote(ctx context.Context, master sshmux.Master, options CreateOptions) (Info, string, error) {
	return createRemote(ctx, master, "", options, remote.Options{})
}

func createRemote(ctx context.Context, master sshmux.Master, root string, options CreateOptions, workspace remote.Options) (Info, string, error) {
	branch, err := options.branch()
	if err != nil {
		return Info{}, "", err
	}

	dir, err := remoteCheckout(ctx, master, options, branch, root)
	if err != nil {
		return Info{}, "", fmt.Errorf("create worktree on %s: %w", master.Host, err)
	}

	item := Info{Host: master.Host, Repo: path.Base(path.Dir(dir)), Name: options.Name, Path: dir, Branch: branch}
	if options.NoTmux {
		return item, "", nil
	}

	workspace.Fork = &remote.ForkOptions{Thread: options.Fork}

	session, _, err := remote.Open(ctx, master.Host, dir, workspace)
	if err != nil {
		return item, "", fmt.Errorf("worktree created at %s:%s, but session setup failed: %w", master.Host, dir, err)
	}

	return item, session.ID, nil
}

const remoteSetup = `unset CDPATH
root=${1:-${GIT_SRC_WORKTREE_DIR:-$HOME/src/worktrees}}
case "$root" in
    '~') root=$HOME ;;
    '~/'*) root=$HOME/${root#*/} ;;
    /*) ;;
    *) root=$HOME/$root ;;
esac
`

func remoteCheckout(ctx context.Context, master sshmux.Master, options CreateOptions, branch, root string) (string, error) {
	const script = `shift
case "$1" in
    '~') source=$HOME ;;
    '~/'*) source=$HOME/${1#*/} ;;
    *) source=$1 ;;
esac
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

	var dir string

	command := shell.RemoteScript(remoteSetup+script, root, options.Directory, options.Base, options.Name, branch)
	err := queryRemote(ctx, master, command, func(channel *sshmux.Control) error {
		var err error

		dir, err = channel.Read()
		if err != nil {
			return fmt.Errorf("read checkout path: %w", err)
		}

		return nil
	})

	return dir, err
}

// DiscoverRemote reads all linked checkouts and their Git status in one SSH
// channel. NUL-delimited fields preserve multiline notes and status output.
func DiscoverRemote(ctx context.Context, master sshmux.Master) ([]Info, error) {
	const script = `for dir in "$root"/*/*; do
    [ -f "$dir/.git" ] || continue
    (
        cd -P -- "$dir" || exit 0
        meta=$(git rev-parse --git-dir 2>/dev/null) || exit 0
        [ -f "$meta/commondir" ] || exit 0
        branch=$(git branch --show-current)
        [ -n "$branch" ] || branch="detached $(git rev-parse --short=8 HEAD)"
        note=
        if [ -f "$meta/wt-note" ]; then note=$(cat "$meta/wt-note"); fi
        status=clean
        if changes=$(git --no-optional-locks status --short --untracked-files=normal 2>&1); then
            if [ -n "$changes" ]; then status=dirty; fi
        else
            status=unknown
        fi
        printf '%s\000' "$PWD" "$branch" "$note" "$status" "$changes"
    )
done
printf '\000'`

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var items []Info

	err := queryRemote(ctx, master, shell.RemoteScript(remoteSetup+script), func(channel *sshmux.Control) error {
		for {
			dir, err := channel.Read()
			if err != nil {
				return fmt.Errorf("read checkout path: %w", err)
			}

			if dir == "" {
				return nil
			}

			item := Info{Host: master.Host, Repo: path.Base(path.Dir(dir)), Name: path.Base(dir), Path: dir}
			for _, field := range []*string{&item.Branch, &item.Note, &item.Status, &item.Changes} {
				*field, err = channel.Read()
				if err != nil {
					return fmt.Errorf("read checkout at %s: %w", dir, err)
				}
			}

			if item.Status == "unknown" {
				item.StatusError, item.Changes = item.Changes, ""
			}

			items = append(items, item)
		}
	})

	return items, err
}

// Release the source connection lock before remote.Open takes any workspace locks.
func queryRemote(ctx context.Context, master sshmux.Master, command string, read func(*sshmux.Control) error) error {
	conn, err := lock.Connection(ctx, master)
	if err != nil {
		return fmt.Errorf("lock SSH connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	channel, err := master.OpenControl(ctx, command)
	if err != nil {
		return fmt.Errorf("open management channel: %w", err)
	}
	defer func() { _ = channel.Close() }()

	return read(channel)
}
