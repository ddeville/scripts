// Package install checks and activates verified Linux tools in a user home.
package install

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/devtools"
)

// Target holds the installed path observed before downloading a replacement.
type Target struct {
	tool                  devtools.Tool
	link, parent, current string
}

var (
	errMissing   = errors.New("not installed")
	errUnmanaged = errors.New("not managed by devbox-bootstrap")
)

// Open checks ownership of the command before any downloads are attempted.
func Open(home string, t devtools.Tool) (*Target, error) {
	link := filepath.Join(home, ".local", "bin", t.Name)
	parent := filepath.Join(home, ".local", "share", "devbox", "tools", t.Name)

	current, err := managedDir(link, parent)
	if err != nil {
		return nil, err
	}

	return &Target{tool: t, link: link, parent: parent, current: current}, nil
}

// Managed also includes broken links that an update can repair.
func (i *Target) Managed() bool {
	return i.current != ""
}

// Status distinguishes repairable problems from commands we don't own.
type Status struct {
	Release devtools.Release `json:"release"`
	Problem string           `json:"problem,omitempty"`
}

// Inspect keeps the original link for the ownership check during activation.
func Inspect(ctx context.Context, home string, t devtools.Tool) (*Target, Status, error) {
	target, err := Open(home, t)
	if err != nil {
		return nil, Status{}, err
	}

	r, err := target.check(ctx)

	status := Status{Release: r}
	if err != nil {
		status.Problem = err.Error()
	}

	return target, status, nil
}

func (i *Target) check(ctx context.Context) (devtools.Release, error) {
	if !i.Managed() {
		return devtools.Release{}, errMissing
	}

	r, err := i.tool.ReadRelease(filepath.Join(i.current, "release.json"))
	if err != nil {
		return devtools.Release{}, fmt.Errorf("check installation: %w", err)
	}

	return r, verify(ctx, i.tool, i.current, i.tool.Version(r.Tag))
}

// Install activates a verified artifact only after the staged command passes its checks.
func (i *Target) Install(ctx context.Context, r devtools.Release, artifact string) error {
	if err := os.MkdirAll(i.parent, 0o700); err != nil {
		return fmt.Errorf("create tools directory: %w", err)
	}

	version := i.tool.Version(r.Tag)
	older, _ := os.ReadDir(i.parent)

	dir, err := os.MkdirTemp(i.parent, version+"-")
	if err != nil {
		return fmt.Errorf("stage installation: %w", err)
	}

	defer func() {
		if i.current != dir {
			_ = os.RemoveAll(dir)
		}
	}()

	if err := unpack(ctx, i.tool, r, artifact, dir); err != nil {
		return err
	}

	if err := verify(ctx, i.tool, dir, version); err != nil {
		return err
	}

	if err := r.WriteReceipt(filepath.Join(dir, "release.json")); err != nil {
		return fmt.Errorf("save installed release: %w", err)
	}

	if err := activate(i.link, dir, i.current); err != nil {
		return err
	}

	prune(i.tool, i.parent, older, i.current)
	i.current = dir

	return nil
}

// Keep the previous runtime for open sessions. Only prune installations
// with a matching receipt that existed before we staged this update.
func prune(t devtools.Tool, parent string, older []os.DirEntry, current string) {
	for _, entry := range older {
		dir := filepath.Join(parent, entry.Name())
		if !entry.IsDir() || dir == current {
			continue
		}

		r, err := t.ReadRelease(filepath.Join(dir, "release.json"))
		if err == nil && strings.HasPrefix(entry.Name(), t.Version(r.Tag)+"-") {
			_ = os.RemoveAll(dir)
		}
	}
}

// Only links to this tool's own version directories belong to the installer.
func managedDir(link, parent string) (string, error) {
	target, err := os.Readlink(link)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	dir := filepath.Dir(filepath.Dir(target))
	if err != nil || filepath.Dir(dir) != parent || filepath.Join(dir, "bin", filepath.Base(link)) != target {
		return "", fmt.Errorf("%s: %w", link, errUnmanaged)
	}

	return dir, nil
}

func activate(link, dir, current string) error {
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return fmt.Errorf("create bin directory: %w", err)
	}

	target := filepath.Join(dir, "bin", filepath.Base(link))
	if current == "" {
		if err := os.Symlink(target, link); err != nil {
			return fmt.Errorf("link executable: %w", err)
		}

		return nil
	}

	tmp := link + "." + rand.Text()
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("stage symlink: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }()

	if dest, err := managedDir(link, filepath.Dir(dir)); err != nil || dest != current {
		return fmt.Errorf("%w: %s changed during installation", os.ErrExist, link)
	}

	if err := os.Rename(tmp, link); err != nil {
		return fmt.Errorf("switch version: %w", err)
	}

	return nil
}

func verify(ctx context.Context, t devtools.Tool, dir, version string) error {
	for _, name := range t.Required {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("check %s package: %w", t.Name, err)
		}
	}

	// Some version commands initialize logs or sockets in the user's profile.
	home, err := os.MkdirTemp("", "devbox-check-*")
	if err != nil {
		return fmt.Errorf("create check directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(home) }()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	executable := filepath.Join(dir, "bin", t.Name)
	arg := cmp.Or(t.VersionArg, "--version")
	cmd := exec.CommandContext(ctx, executable, arg) // #nosec G204 -- Fixed catalog command in the tool's private installation.
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "XDG_RUNTIME_DIR=" + home, "TMPDIR=" + home, "PATH=/usr/bin:/bin"}

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("run %s %s: %w", t.Name, arg, err)
	}

	for field := range strings.FieldsSeq(string(out)) {
		if t.Version(field) == version {
			return nil
		}
	}

	return fmt.Errorf("%w: %s did not report version %s", devtools.ErrRelease, t.Name, version)
}
