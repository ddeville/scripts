package install

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	if !fs.ValidPath(l.Root) || l.Root == "." || len(l.Links) == 0 {
		return fmt.Errorf("%w: expected a configuration root and explicit links", os.ErrInvalid)
	}

	for j, name := range l.Links {
		if !fs.ValidPath(name) {
			return fmt.Errorf("%w: invalid link %q", os.ErrInvalid, name)
		}

		for _, other := range l.Links[:j] {
			if name == "." || other == "." || name == other || strings.HasPrefix(name, other+"/") || strings.HasPrefix(other, name+"/") {
				return fmt.Errorf("%w: overlapping links %q and %q", os.ErrInvalid, name, other)
			}
		}
	}

	return nil
}

func (i *Target) versionDir(target, entry string) string {
	dir, ok := strings.CutSuffix(target, "/"+entry)
	if !ok || filepath.Dir(dir) != i.parent || filepath.Join(dir, entry) != target {
		return ""
	}

	return dir
}

func (i *Target) activate(dir string) error {
	home, err := os.OpenRoot(i.home)
	if err != nil {
		return fmt.Errorf("open home: %w", err)
	}
	defer func() { _ = home.Close() }()

	i.active.after = filepath.Join(dir, i.entry)
	if err := publish(home, append([]link{i.active}, i.public...)); err != nil {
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
func publish(home *os.Root, links []link) (err error) {
	var created []link

	defer func() {
		if err != nil {
			for _, l := range created {
				if target, _ := home.Readlink(l.path); target == l.after {
					_ = home.Remove(l.path)
				}
			}
		}
	}()

	var change *link

	for _, l := range links {
		if l.before != "" {
			if target, err := readLink(home, l.path); err != nil || target != l.before {
				return fmt.Errorf("%w: %s changed during installation", os.ErrExist, l.path)
			}

			if l.before != l.after {
				change = &l
			}

			continue
		}

		if err := home.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
			return fmt.Errorf("create link directory: %w", err)
		}

		if err := home.Symlink(l.after, l.path); err != nil {
			return fmt.Errorf("link installation: %w", err)
		}

		created = append(created, l)
	}

	if change == nil {
		return nil
	}

	tmp := change.path + "." + rand.Text()
	if err := home.Symlink(change.after, tmp); err != nil {
		return fmt.Errorf("stage symlink: %w", err)
	}
	defer func() { _ = home.Remove(tmp) }()

	if dest, err := readLink(home, change.path); err != nil || dest != change.before {
		return fmt.Errorf("%w: %s changed during installation", os.ErrExist, change.path)
	}

	if err := home.Rename(tmp, change.path); err != nil {
		return fmt.Errorf("switch version: %w", err)
	}

	return nil
}
