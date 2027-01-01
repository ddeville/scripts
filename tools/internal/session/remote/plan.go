package remote

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

// A workspace survives renames, moves, and replacement of the local server.
type workspace struct {
	Host string `json:"host"`
	Path string `json:"path"`
	Name string `json:"name"`
}

func (w workspace) prefix() string {
	sum := sha256.Sum256([]byte(w.Host + "\x00" + w.Path + "\x00" + w.Name))
	return fmt.Sprintf("tm-%x.", sum[:10])
}

type remoteSession struct {
	workspace

	Request    string `json:"request"`
	Connection string `json:"connection"`
	Helper     string `json:"helper"`
	Agent      string `json:"agent,omitempty"`
	target     tmux.Session
}

type window struct {
	role, terminal string
	pane           tmux.Attachment
}

type plan struct {
	start    []window
	ended    []tmux.Attachment
	deferred []string
	live     bool // A usable pane in the target session.
	rebuild  bool
}

func (w *window) inSession(id string) bool {
	return w.pane.ID == "" || w.pane.SessionID == id
}

var roles = []string{"repo", "editor", "codex", "shell"}

type planMode uint8

const (
	openProject planMode = iota
	openBare
	reconnectOnly
)

// An explicit open reconciles the entire workspace, including moved panes.
// A recovery job may only resume interrupted panes on its own connection.
func (s remoteSession) plan(panes map[string]tmux.Attachment, inventory zmx.Inventory, mode planMode) (plan, error) {
	var result plan

	prefix := s.prefix()
	attached := make(map[string]bool)
	moved := false

	for _, p := range panes {
		if p.Host != s.Host || zmx.Role(p.Terminal) == "" {
			continue
		}

		if mode == reconnectOnly {
			if !s.interrupted(p) {
				continue
			}
		} else if !strings.HasPrefix(p.Terminal, prefix) {
			continue
		}

		attached[p.Terminal] = true
		if !p.Dead {
			if p.SessionID == s.target.ID {
				result.live = true
			} else {
				moved = true
			}

			continue
		}

		switch inventory[p.Terminal] {
		case zmx.Missing:
			result.ended = append(result.ended, p)
		case zmx.Unreachable:
			result.deferred = append(result.deferred, p.ID)
		case zmx.Attached, zmx.Detached:
			result.start = append(result.start, window{role: zmx.Role(p.Terminal), terminal: p.Terminal, pane: p})
		}
	}

	if mode != reconnectOnly {
		for id, state := range inventory {
			if !strings.HasPrefix(id, prefix) || attached[id] {
				continue
			}

			role := zmx.Role(id)
			if role == "" {
				return plan{}, fmt.Errorf("%w: invalid remote terminal ID", os.ErrInvalid)
			}

			if state == zmx.Unreachable {
				result.deferred = append(result.deferred, id)
				continue
			}

			result.start = append(result.start, window{role: role, terminal: id})
		}

		switch {
		case !result.live && !moved && len(result.start) == 0 && len(result.deferred) == 0:
			result.rebuild = true
			if mode == openBare {
				result.start = []window{{role: "shell"}}
			} else {
				result.start = []window{{role: "repo"}, {role: "editor"}, {role: "codex"}}
			}
		case !result.live && (moved || len(result.start) != 0):
			// Moved panes remain in their new homes. Leave a usable window here too.
			if !slices.ContainsFunc(result.start, func(w window) bool { return w.inSession(s.target.ID) }) {
				result.start = append(result.start, window{role: "shell"})
			}
		}
	}

	slices.SortFunc(result.start, func(a, b window) int {
		return cmp.Or(cmp.Compare(slices.Index(roles, a.role), slices.Index(roles, b.role)), cmp.Compare(a.terminal, b.terminal), cmp.Compare(a.pane.ID, b.pane.ID))
	})
	slices.Sort(result.deferred)

	return result, nil
}
