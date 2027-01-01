package agents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ddeville/scripts/tools/internal/codex/remote"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

var titleID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-(?:[0-9a-f]{12}|[0-9a-f]{5}\.\.\.)$`)

// ErrPaneMatch means a conversation could not be resolved to exactly one live pane.
var ErrPaneMatch = errors.New("thread must be open in exactly one tmux pane")

// Only the thread identity and its location matter after a pane scan.
type agentPane struct {
	id            string
	sessionNumber int
	source        source
	prefix        string
}

func scanPanes(ctx context.Context, server string) ([]agentPane, error) {
	panes, err := tmux.ListPanes(ctx, server, remote.HostOption)
	if err != nil {
		return nil, fmt.Errorf("scan agent panes: %w", err)
	}

	return agentPanes(panes), nil
}

// ResolvePane rechecks the live panes against the snapshot's loaded IDs so
// truncated titles cannot resolve ambiguously or switch to a different host.
func (s *Snapshot) ResolvePane(ctx context.Context, id string) (string, error) {
	panes, err := scanPanes(ctx, "")
	if err != nil {
		return "", err
	}

	matched := matchPanes(s.IDs, panes)[id]
	if len(matched) != 1 {
		return "", fmt.Errorf("%w, found %d", ErrPaneMatch, len(matched))
	}

	return matched[0], nil
}

// A managed shell can run Codex at any time. A standalone host marker is
// valid only while its wrapper runs.
func paneSource(pane tmux.Pane) (source, bool) {
	switch {
	case pane.Dead:
		return source{}, false
	case pane.Host != "" || pane.Terminal != "" || pane.Connection != "":
		if pane.Host == "" || pane.Connection == "" || zmx.Role(pane.Terminal) == "" {
			return source{}, false
		}

		return source{host: pane.Host, connection: pane.Connection}, true
	case pane.Command == "codex-remote" && pane.Marker != "":
		return source{host: pane.Marker, connection: remote.ConnectionID}, true
	default:
		return source{}, pane.Command == "codex"
	}
}

func agentPanes(panes []tmux.Pane) []agentPane {
	var agents []agentPane

	for _, pane := range panes {
		s, ok := paneSource(pane)
		if !ok {
			continue
		}

		title := pane.Title
		if i := strings.LastIndex(title, " | "); i >= 0 {
			title = title[i+3:]
		}

		if titleID.MatchString(title) {
			agents = append(agents, agentPane{
				id: pane.ID, sessionNumber: pane.SessionNumber,
				source: s, prefix: strings.TrimSuffix(title, "..."),
			})
		}
	}

	return agents
}

func matchPanes(ids []string, panes []agentPane) map[string][]string {
	matches := map[string][]string{}

	for _, pane := range panes {
		var candidates []string

		for _, id := range ids {
			host, thread := splitID(id)
			if host == pane.source.host && strings.HasPrefix(thread, pane.prefix) {
				candidates = append(candidates, id)
			}
		}

		if len(candidates) == 1 && !slices.Contains(matches[candidates[0]], pane.id) {
			id := candidates[0]
			matches[id] = append(matches[id], pane.id)
		}
	}

	return matches
}
