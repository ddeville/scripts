package install

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type link struct {
	path, before, after string
}

func readLink(home *os.Root, path string) (string, error) {
	target, err := home.Readlink(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("%w: %w", errUnmanaged, err)
	}

	return target, nil
}

func (i *Target) inspectLinks(layout Layout, parent string) error {
	home, err := os.OpenRoot(i.home)
	if err != nil {
		return fmt.Errorf("open home: %w", err)
	}
	defer func() { _ = home.Close() }()

	path := layout.Direct
	if path == "" {
		if err := layout.validateTree(); err != nil {
			return err
		}

		path = filepath.Join(parent, "current")
	}

	before, err := readLink(home, path)
	if err != nil {
		return err
	}

	i.active = link{path: path, before: before}
	if before != "" {
		i.current = i.versionDir(before, i.entry)
		if i.current == "" {
			return fmt.Errorf("%s: %w", path, errUnmanaged)
		}
	}

	for _, name := range layout.Links {
		dest := filepath.Join(layout.Root, name)

		target, err := readLink(home, dest)
		if err != nil {
			return err
		}

		next := filepath.Join(i.home, path, name)
		if target != "" && target != next {
			// A direct link from a single-entry installation must have a matching receipt.
			dir := i.versionDir(target, filepath.Join(i.entry, name))
			if len(layout.Links) != 1 || before != "" || dir == "" || !i.ownsVersion(dir) {
				return fmt.Errorf("%s: %w", dest, errUnmanaged)
			}

			i.current = dir
		}

		i.public = append(i.public, link{path: dest, before: target, after: next})
	}

	return nil
}

func (l Layout) validateTree() error {
	if !fs.ValidPath(l.Root) || l.Root == "." || len(l.Links)+len(l.SharedDirs) == 0 {
		return fmt.Errorf("%w: expected a configuration root and exported paths", os.ErrInvalid)
	}

	paths := slices.Concat(l.Links, l.OptionalLinks, l.SharedDirs)
	if l.Settings != nil {
		paths = append(paths, l.Settings.Path)
	}

	for j, name := range paths {
		if !fs.ValidPath(name) {
			return fmt.Errorf("%w: invalid link %q", os.ErrInvalid, name)
		}

		for _, other := range paths[:j] {
			if name == "." || other == "." || name == other || strings.HasPrefix(name, other+"/") || strings.HasPrefix(other, name+"/") {
				return fmt.Errorf("%w: overlapping links %q and %q", os.ErrInvalid, name, other)
			}
		}
	}

	return nil
}

// Include existing symlinks so a removed script follows the same ownership
// checks and rollback path as a withdrawn optional link.
func (l Layout) optionalPaths(home, files *os.Root) ([]string, error) {
	paths := slices.Clone(l.OptionalLinks)

	for _, dir := range l.SharedDirs {
		entries, err := fs.ReadDir(files.FS(), dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("list bundled %s: %w", dir, err)
		}

		for _, entry := range entries {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}

		dest := filepath.Join(l.Root, dir)

		existing, err := fs.ReadDir(home.FS(), dest)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("list shared %s: %w", dest, err)
		}

		for _, entry := range existing {
			if entry.Type()&fs.ModeSymlink != 0 {
				paths = append(paths, filepath.Join(dir, entry.Name()))
			}
		}
	}

	slices.Sort(paths)

	return slices.Compact(paths), nil
}

// Resolve optional paths against the same version for both checks and activation.
func (i *Target) plan(dir string) ([]link, fileUpdate, error) {
	layout := i.pkg.Layout()
	if len(layout.OptionalLinks) == 0 && len(layout.SharedDirs) == 0 && layout.Settings == nil {
		return i.public, fileUpdate{}, nil
	}

	home, err := os.OpenRoot(i.home)
	if err != nil {
		return nil, fileUpdate{}, fmt.Errorf("open home: %w", err)
	}
	defer func() { _ = home.Close() }()

	files, err := os.OpenRoot(filepath.Join(dir, i.entry))
	if err != nil {
		return nil, fileUpdate{}, fmt.Errorf("open installed files: %w", err)
	}
	defer func() { _ = files.Close() }()

	paths, err := layout.optionalPaths(home, files)
	if err != nil {
		return nil, fileUpdate{}, err
	}

	links := slices.Clone(i.public)

	for _, name := range paths {
		dest := filepath.Join(layout.Root, name)
		next := filepath.Join(i.home, i.active.path, name)

		if _, err := files.Lstat(name); errors.Is(err, os.ErrNotExist) {
			// Only withdraw a link pointing to our own version.
			if target, _ := home.Readlink(dest); target == next {
				links = append(links, link{path: dest, before: target})
			}

			continue
		} else if err != nil {
			return nil, fileUpdate{}, fmt.Errorf("inspect optional path %s: %w", name, err)
		}

		target, err := readLink(home, dest)
		if err != nil {
			return nil, fileUpdate{}, err
		}

		if target != "" && target != next {
			return nil, fileUpdate{}, fmt.Errorf("%s: %w", dest, errUnmanaged)
		}

		links = append(links, link{path: dest, before: target, after: next})
	}

	if layout.Settings == nil {
		return links, fileUpdate{}, nil
	}

	update, err := layout.Settings.prepare(home, files, layout.Root)

	return links, update, err
}

func (i *Target) versionDir(target, entry string) string {
	dir, ok := strings.CutSuffix(target, "/"+entry)
	if !ok || filepath.Dir(dir) != i.parent || filepath.Join(dir, entry) != target {
		return ""
	}

	return dir
}

func (i *Target) activate(dir string) error {
	links, update, err := i.plan(dir)
	if err != nil {
		return err
	}

	home, err := os.OpenRoot(i.home)
	if err != nil {
		return fmt.Errorf("open home: %w", err)
	}
	defer func() { _ = home.Close() }()

	i.active.after = filepath.Join(dir, i.entry)
	if i.active.before == "" {
		links = append([]link{i.active}, links...)
	} else {
		links = append(links, i.active)
	}

	if err := publish(home, links, update); err != nil {
		return err
	}

	i.active.before = i.active.after
	for j := range i.public {
		i.public[j].before = i.public[j].after
	}

	return nil
}

// Create missing links before atomically switching the one existing link that
// changes. Public links stay in place on subsequent upgrades.
func publish(home *os.Root, links []link, update fileUpdate) (err error) {
	var applied []link

	defer func() {
		if err != nil {
			for _, l := range slices.Backward(applied) {
				l.before, l.after = l.after, l.before
				err = errors.Join(err, l.apply(home))
			}
		}
	}()

	for _, l := range links {
		if err := l.apply(home); err != nil {
			return err
		}

		if l.before != l.after {
			applied = append(applied, l)
		}
	}

	if update.changed() {
		return update.write(home)
	}

	return nil
}

func (l link) apply(home *os.Root) error {
	if l.before == "" {
		if err := home.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
			return fmt.Errorf("create link directory: %w", err)
		}

		if err := home.Symlink(l.after, l.path); err != nil {
			return fmt.Errorf("link installation: %w", err)
		}

		return nil
	}

	if target, err := readLink(home, l.path); err != nil || target != l.before {
		return fmt.Errorf("%w: %s changed during installation", os.ErrExist, l.path)
	}

	if l.after == "" {
		if err := home.Remove(l.path); err != nil {
			return fmt.Errorf("remove obsolete link: %w", err)
		}

		return nil
	}

	if l.before == l.after {
		return nil
	}

	tmp := l.path + "." + rand.Text()
	if err := home.Symlink(l.after, tmp); err != nil {
		return fmt.Errorf("stage symlink: %w", err)
	}
	defer func() { _ = home.Remove(tmp) }()

	if dest, err := readLink(home, l.path); err != nil || dest != l.before {
		return fmt.Errorf("%w: %s changed during installation", os.ErrExist, l.path)
	}

	if err := home.Rename(tmp, l.path); err != nil {
		return fmt.Errorf("switch version: %w", err)
	}

	return nil
}
