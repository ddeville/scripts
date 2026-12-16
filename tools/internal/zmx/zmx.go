// Package zmx describes persistent remote terminals and their shell commands.
package zmx

import (
	"crypto/rand"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/ddeville/scripts/tools/internal/shell"
)

// State preserves the distinction between a missing session and an unresponsive one.
type State int

// A missing entry has the zero value. An unreachable entry still owns its ID.
const (
	Missing State = iota
	Unreachable
	Detached
	Attached
)

// Inventory is a snapshot of all terminals in the remote socket directory.
type Inventory map[string]State

// Parse reads the full listing. The short listing hides unresponsive terminals.
func Parse(list string) (Inventory, error) {
	inventory := make(Inventory)

	for line := range strings.Lines(list) {
		field, rest, tab := strings.Cut(strings.TrimSpace(line), "\t")

		name, ok := strings.CutPrefix(field, "name=")
		if !tab || !ok || name == "" {
			return nil, fmt.Errorf("%w: unexpected zmx listing", os.ErrInvalid)
		}

		state := Unreachable

		for attr := range strings.SplitSeq(rest, "\t") {
			if attr == "status=unreachable" || strings.HasPrefix(attr, "err=") {
				state = Unreachable
				break
			}

			if clients, ok := strings.CutPrefix(attr, "clients="); ok {
				count, err := strconv.ParseUint(clients, 10, 32)
				if err != nil {
					return nil, fmt.Errorf("invalid zmx client count: %w", err)
				}

				state = Detached
				if count > 0 {
					state = Attached
				}
			}
		}

		inventory[name] = state
	}

	return inventory, nil
}

var terminalID = regexp.MustCompile(`^tm-[0-9a-f]{20}\.(repo|editor|codex|shell)-[A-Z2-7]{13}$`)

// Role returns the role of a managed terminal, or an empty string for other sessions.
func Role(id string) string {
	if match := terminalID.FindStringSubmatch(id); match != nil {
		return match[1]
	}

	return ""
}

// NewID assigns a distinct identity to each terminal, including repeated splits.
func NewID(prefix, role string) string {
	return prefix + role + "-" + rand.Text()[:13]
}

func command(script string, args ...string) string {
	// The login's XDG_RUNTIME_DIR can disappear when SSH disconnects.
	const setup = `unset ZMX_SESSION ZMX_SESSION_PREFIX
export ZMX_DIR="${ZMX_DIR:-$HOME/.cache/tm-zmx}" ZMX_DIR_MODE=0700 ZMX_LOG_MODE=0600
`

	return shell.RemoteScript(setup+script, args...)
}

// Inspect resolves a workspace and holds one SSH session during pane startup.
// Each blank line requests another inventory on the same channel.
func Inspect(request string) string {
	const script = `command -v zmx >/dev/null || { echo 'Install zmx on the SSH host first' >&2; exit 1; }
if [ -n "$1" ]; then
    unset CDPATH
    cd -P -- "$HOME"
    cd -P -- "$1"
    printf '%s' "$PWD"
fi
printf '\000'
while :; do
    zmx list
    printf '\000'
    read -r next || break
done`

	return command(script, request)
}

// Stop returns a full listing after the kills. A missing live terminal may
// still be starting. Dead panes can already be gone, even in a mixed window.
func Stop(live, dead []string) string {
	var script string
	if len(live) > 0 {
		script = "zmx kill " + shell.Join(live...) + " >/dev/null\n"
	}

	if len(dead) > 0 {
		script += "zmx kill " + shell.Join(dead...) + " >/dev/null || :\n"
	}

	return command(script + "zmx list\nprintf '\\000'")
}

// Attach starts a new terminal in dir or reattaches when dir is empty.
func Attach(id, dir string) string {
	const script = `export ZMX_NO_DETACH_KEY=1
# Reserve status 255 for lost or refused SSH sessions.
trap '[ "$?" != 255 ] || exit 1' EXIT
if [ -z "$3" ]; then
    zmx get "$2" >/dev/null
    # If the terminal exits between get and attach, never relaunch its program.
    set -- "$2" /bin/sh -c 'exit 1'
else
    unset CDPATH
    cd -P -- "$3"
    case "$1" in
    editor) set -- "$2" sh -c "exec ${EDITOR:-nvim}" ;;
    codex) set -- "$2" codex ;;
    *)
        if fish=$(command -v fish); then
            export SHELL="$fish"
        fi
        set -- "$2"
        ;;
    esac
fi
printf '\000'
zmx attach "$@"`

	return command(script, Role(id), id, dir)
}
