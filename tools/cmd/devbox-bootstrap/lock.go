package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/tool"
	"github.com/ddeville/scripts/tools/internal/devtools/tool/download"
)

type lockfile struct {
	path  string
	tools map[string]download.Release
}

func readLock(home string) (lockfile, error) {
	path, err := configPath(home, "tools.lock.yaml")
	if err != nil {
		return lockfile{}, err
	}

	lock := lockfile{path: path}

	data, err := os.ReadFile(path) // #nosec G304 -- Fixed filename in the user's configuration directory.
	if errors.Is(err, os.ErrNotExist) {
		return lock, nil
	}

	if err != nil {
		return lockfile{}, fmt.Errorf("read lockfile: %w", err)
	}

	if err := yaml.Unmarshal(data, &lock.tools); err != nil {
		return lockfile{}, fmt.Errorf("decode %s: %w", path, err)
	}

	return lock, nil
}

func lockCommand(names []string, variants map[string][]tool.Spec) *cobra.Command {
	return &cobra.Command{
		Use:       "lock [tool...]",
		Short:     "Refresh all or selected tools in tools.lock.yaml without installing them",
		ValidArgs: names,
		Args:      cobra.OnlyValidArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find home: %w", err)
			}

			lock, err := readLock(home)
			if err != nil {
				return err
			}

			changes, err := lock.refresh(cmd.Context(), variants, args)
			if err != nil {
				return err
			}

			if len(changes) == 0 {
				cmd.Println("Lockfile is up to date.")
			}

			for _, name := range changes {
				cmd.Printf("%-8s %s\n", name, lock.tools[name].Tag)
			}

			return nil
		},
	}
}

func (l *lockfile) refresh(ctx context.Context, variants map[string][]tool.Spec, selected []string) ([]string, error) {
	d, err := download.New()
	if err != nil {
		return nil, fmt.Errorf("initialize downloads: %w", err)
	}

	next := make(map[string]download.Release)
	if len(selected) > 0 {
		maps.Copy(next, l.tools)
	}

	var changes []string

	for _, name := range slices.Sorted(maps.Keys(variants)) {
		if len(selected) > 0 && !slices.Contains(selected, name) {
			continue
		}

		r, err := d.Latest(ctx, variants[name])
		if err != nil {
			return nil, fmt.Errorf("lock %s: %w", name, err)
		}

		next[name] = r

		prev := l.tools[name]
		if prev.Tag != r.Tag || !maps.Equal(prev.Digests, r.Digests) {
			changes = append(changes, name)
		}
	}

	if len(changes) == 0 && len(next) == len(l.tools) {
		return nil, nil
	}

	if err := devtools.WriteFile(l.path, func(w io.Writer) error {
		enc := yaml.NewEncoder(w)
		enc.SetIndent(2)

		return enc.Encode(next)
	}); err != nil {
		return nil, fmt.Errorf("write %s: %w", l.path, err)
	}

	l.tools = next

	return changes, nil
}
