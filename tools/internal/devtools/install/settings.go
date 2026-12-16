package install

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Settings combines a bundled file with a writable file on the target.
type Settings struct {
	Source, Path string
	Merge        func(local, shared []byte) ([]byte, error)
}

type fileUpdate struct {
	path          string
	before, after []byte
}

func (s Settings) prepare(home, files *os.Root, root string) (fileUpdate, error) {
	shared, err := files.ReadFile(s.Source)
	if err != nil {
		return fileUpdate{}, fmt.Errorf("read shared settings: %w", err)
	}

	path := filepath.Join(root, s.Path)

	local, err := readSettings(home, path)
	if err != nil {
		return fileUpdate{}, err
	}

	merged, err := s.Merge(local, shared)
	if err != nil {
		return fileUpdate{}, fmt.Errorf("merge %s: %w", path, err)
	}

	return fileUpdate{path: path, before: local, after: merged}, nil
}

func (u fileUpdate) changed() bool {
	return !bytes.Equal(u.before, u.after)
}

func readSettings(home *os.Root, path string) ([]byte, error) {
	info, err := home.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("inspect settings: %w", err)
	}

	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w: expected a regular file", path, errUnmanaged)
	}

	data, err := home.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}

	return data, nil
}

func (u fileUpdate) write(home *os.Root) error {
	tmp := u.path + "." + rand.Text()

	f, err := home.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("stage settings: %w", err)
	}
	defer func() { _ = home.Remove(tmp) }()

	_, err = f.Write(u.after)
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("write settings: %w", err)
	}

	if u.before == nil {
		if err := home.Link(tmp, u.path); err != nil {
			return fmt.Errorf("create settings: %w", err)
		}

		return nil
	}

	current, err := readSettings(home, u.path)
	if err != nil {
		return err
	}

	if current == nil || !bytes.Equal(current, u.before) {
		return fmt.Errorf("%w: %s changed during installation", os.ErrExist, u.path)
	}

	if err := home.Rename(tmp, u.path); err != nil {
		return fmt.Errorf("replace settings: %w", err)
	}

	return nil
}
