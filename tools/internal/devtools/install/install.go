// Package install checks and activates tools and configuration bundles in a user home.
package install

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ddeville/scripts/tools/internal/devtools"
)

// ID distinguishes a tool from the configuration with the same name.
type ID struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Package describes how to validate and install one catalog entry.
type Package interface {
	ID() ID
	Version(r devtools.Receipt) (string, error)
	Layout() Layout
	Unpack(ctx context.Context, r devtools.Receipt, root *os.Root, src *os.File) error
	Verify(ctx context.Context, dir, version string) error
}

// Layout describes where a package is stored and how it is exposed to the user.
type Layout struct {
	Link   string // User-facing symlink relative to the home directory.
	Parent string // Version directory relative to ~/.local/share/devbox.
	Entry  string // Target of the symlink relative to the staged version.
}

// Target keeps the link observed before preparing a replacement.
type Target struct {
	pkg                          Package
	link, parent, entry, current string
}

var (
	errMissing   = errors.New("not installed")
	errUnmanaged = errors.New("not managed by devbox-bootstrap")
)

// Open checks ownership of the link before preparing a replacement.
func Open(home string, pkg Package) (*Target, error) {
	layout := pkg.Layout()
	target := &Target{
		pkg:    pkg,
		link:   filepath.Join(home, layout.Link),
		parent: filepath.Join(home, ".local", "share", "devbox", layout.Parent),
		entry:  layout.Entry,
	}

	current, err := target.managedDir()
	if err != nil {
		return nil, err
	}

	target.current = current

	return target, nil
}

// Managed also includes broken links that an update can repair.
func (i *Target) Managed() bool {
	return i.current != ""
}

// Status distinguishes repairable problems from commands we don't own.
type Status struct {
	Receipt devtools.Receipt `json:"receipt"`
	Problem string           `json:"problem,omitempty"`
}

// Inspect keeps the original link for the ownership check during activation.
func Inspect(ctx context.Context, home string, pkg Package) (*Target, Status, error) {
	target, err := Open(home, pkg)
	if err != nil {
		return nil, Status{}, err
	}

	r, err := target.check(ctx)

	status := Status{Receipt: r}
	if err != nil {
		status.Problem = err.Error()
	}

	return target, status, nil
}

func (i *Target) check(ctx context.Context) (devtools.Receipt, error) {
	if !i.Managed() {
		return devtools.Receipt{}, errMissing
	}

	r, err := devtools.ReadReceipt(filepath.Join(i.current, "release.json"))
	if err != nil {
		return devtools.Receipt{}, fmt.Errorf("check installation: %w", err)
	}

	version, err := i.pkg.Version(r)
	if err != nil {
		return devtools.Receipt{}, fmt.Errorf("check installed receipt: %w", err)
	}

	if err := i.pkg.Verify(ctx, i.current, version); err != nil {
		return r, fmt.Errorf("verify installation: %w", err)
	}

	return r, nil
}

// Install activates a verified artifact only after staging and checking its contents.
func (i *Target) Install(ctx context.Context, r devtools.Receipt, artifact string) error {
	version, err := i.pkg.Version(r)
	if err != nil {
		return fmt.Errorf("check incoming receipt: %w", err)
	}

	if err := os.MkdirAll(i.parent, 0o700); err != nil {
		return fmt.Errorf("create installation directory: %w", err)
	}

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

	if err := unpack(ctx, i.pkg, r, artifact, dir); err != nil {
		return err
	}

	if err := i.pkg.Verify(ctx, dir, version); err != nil {
		return fmt.Errorf("verify staged package: %w", err)
	}

	if err := r.WriteReceipt(filepath.Join(dir, "release.json")); err != nil {
		return fmt.Errorf("save installed release: %w", err)
	}

	if err := i.activate(dir); err != nil {
		return err
	}

	i.prune(older)
	i.current = dir

	return nil
}

// Keep the previous runtime for open sessions. Only prune installations
// with a matching receipt that existed before we staged this update.
func (i *Target) prune(older []os.DirEntry) {
	for _, entry := range older {
		dir := filepath.Join(i.parent, entry.Name())
		if !entry.IsDir() || dir == i.current {
			continue
		}

		r, err := devtools.ReadReceipt(filepath.Join(dir, "release.json"))
		if err != nil {
			continue
		}

		version, err := i.pkg.Version(r)
		if err == nil && strings.HasPrefix(entry.Name(), version+"-") {
			_ = os.RemoveAll(dir)
		}
	}
}

// Only links to this package's own version directories belong to the installer.
func (i *Target) managedDir() (string, error) {
	target, err := os.Readlink(i.link)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	dir, ok := strings.CutSuffix(target, string(filepath.Separator)+i.entry)
	if err != nil || !ok || filepath.Dir(dir) != i.parent || filepath.Join(dir, i.entry) != target {
		return "", fmt.Errorf("%s: %w", i.link, errUnmanaged)
	}

	return dir, nil
}

func (i *Target) activate(dir string) error {
	if err := os.MkdirAll(filepath.Dir(i.link), 0o700); err != nil {
		return fmt.Errorf("create link directory: %w", err)
	}

	target := filepath.Join(dir, i.entry)
	if i.current == "" {
		if err := os.Symlink(target, i.link); err != nil {
			return fmt.Errorf("link installation: %w", err)
		}

		return nil
	}

	tmp := i.link + "." + rand.Text()
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("stage symlink: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }()

	if dest, err := i.managedDir(); err != nil || dest != i.current {
		return fmt.Errorf("%w: %s changed during installation", os.ErrExist, i.link)
	}

	if err := os.Rename(tmp, i.link); err != nil {
		return fmt.Errorf("switch version: %w", err)
	}

	return nil
}
