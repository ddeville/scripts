// Package install checks and activates tools and configuration bundles in a user home.
package install

import (
	"context"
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

// Layout exposes either a single executable or a tree with stable public links.
type Layout struct {
	Parent        string    // Version directory relative to ~/.local/share/devbox.
	Entry         string    // Target of the symlink relative to the staged version.
	Direct        string    // Direct executable link relative to home.
	Root          string    // Home-relative root for a tree.
	Links         []string  // Paths under Root exposed through the tree's current version.
	OptionalLinks []string  // Expose only when supplied by this version.
	SharedDirs    []string  // Directories whose children are linked individually.
	Settings      *Settings // Shared values merged into a writable file under Root.
}

// Target keeps the links observed before preparing a replacement.
type Target struct {
	pkg                          Package
	home, parent, entry, current string
	active                       link
	public                       []link
}

var (
	errMissing   = errors.New("not installed")
	errUnmanaged = errors.New("not managed by devbox-bootstrap")
)

// Open checks ownership of the links before preparing a replacement.
func Open(home string, pkg Package) (*Target, error) {
	layout := pkg.Layout()
	parent := filepath.Join(".local", "share", "devbox", layout.Parent)
	target := &Target{
		pkg:    pkg,
		home:   home,
		parent: filepath.Join(home, parent),
		entry:  layout.Entry,
	}

	if err := target.inspectLinks(layout, parent); err != nil {
		return nil, err
	}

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

	links, update, err := i.plan(i.current)
	if err != nil {
		return devtools.Receipt{}, err
	}

	for _, l := range links {
		if l.before != l.after {
			return devtools.Receipt{}, fmt.Errorf("%w: missing or outdated link %s", errMissing, l.path)
		}
	}

	if update.changed() {
		return devtools.Receipt{}, fmt.Errorf("%w: missing or outdated settings in %s", errMissing, update.path)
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

		if i.ownsVersion(dir) {
			_ = os.RemoveAll(dir)
		}
	}
}

func (i *Target) ownsVersion(dir string) bool {
	r, err := devtools.ReadReceipt(filepath.Join(dir, "release.json"))
	if err != nil {
		return false
	}

	version, err := i.pkg.Version(r)

	return err == nil && strings.HasPrefix(filepath.Base(dir), version+"-")
}
