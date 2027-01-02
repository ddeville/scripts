package zmx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Terminals identifies the managed terminals reviewed for closure.
type Terminals []string

func runLocal(ctx context.Context, args ...string) ([]byte, error) {
	// Use full IDs and omit the arrow zmx prints next to the current terminal.
	cmd := exec.CommandContext(ctx, "zmx", args...) // #nosec G204 G702 -- Only list and kill with managed terminal IDs, passed as separate arguments.
	cmd.Env = append(cmd.Environ(), "ZMX_SESSION=", "ZMX_SESSION_PREFIX=")

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("zmx %s: %w", args[0], err)
	}

	return out, nil
}

func localInventory(ctx context.Context) (Inventory, error) {
	out, err := runLocal(ctx, "list")
	if err != nil {
		return nil, err
	}

	return Parse(string(out))
}

// LocalTerminals includes detached terminals and panes moved to other sessions.
func LocalTerminals(ctx context.Context, prefixes []string) (Terminals, error) {
	inventory, err := localInventory(ctx)
	if err != nil {
		return nil, err
	}

	var ids Terminals

	for id, state := range inventory {
		if Role(id) == "" || !slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(id, prefix) }) {
			continue
		}

		if state == Unreachable {
			return nil, fmt.Errorf("%w: unreachable terminal %s", os.ErrDeadlineExceeded, id)
		}

		ids = append(ids, id)
	}

	slices.Sort(ids)

	return ids, nil
}

// Roles lists the windows or splits that will close.
func (ids Terminals) Roles() []string {
	roles := make([]string, len(ids))
	for i, id := range ids {
		roles[i] = Role(id)
	}

	return roles
}

// Close stops the caller's terminal last, since that also ends this process.
func (ids Terminals) Close(ctx context.Context) error {
	current := os.Getenv("ZMX_SESSION")

	i := slices.Index(ids, current)
	if i == -1 {
		return ids.kill(ctx)
	}

	others := slices.Delete(slices.Clone(ids), i, i+1)
	if err := others.kill(ctx); err != nil {
		return err
	}

	return Terminals{current}.kill(ctx)
}

func (ids Terminals) kill(ctx context.Context) error {
	if len(ids) == 0 {
		return nil
	}

	if _, err := runLocal(ctx, append([]string{"kill"}, ids...)...); err != nil {
		return err
	}

	// A successful kill can leave an unreachable terminal behind.
	inventory, err := localInventory(ctx)
	if err != nil {
		return err
	}

	for _, id := range ids {
		if inventory[id] != Missing {
			return fmt.Errorf("%w: terminal %s is still running", os.ErrInvalid, id)
		}
	}

	return nil
}
