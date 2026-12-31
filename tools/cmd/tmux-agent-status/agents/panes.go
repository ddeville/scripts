package agents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/zmx"
)

var titleID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-(?:[0-9a-f]{12}|[0-9a-f]{5}\.\.\.)$`)

// ErrPaneMatch means a conversation could not be resolved to exactly one live pane.
var ErrPaneMatch = errors.New("thread must be open in exactly one tmux pane")

// ResolvePane rechecks the live panes against the snapshot's loaded IDs so
// truncated titles cannot resolve ambiguously or switch to a different host.
func (s *Snapshot) ResolvePane(ctx context.Context, id string) (string, error) {
	panes, err := tmux.ListPanes(ctx)
	if err != nil {
		return "", fmt.Errorf("match agent panes: %w", err)
	}

	matched := matchPanes(s.IDs, panes)[id]
	if len(matched) != 1 {
		return "", fmt.Errorf("%w, found %d", ErrPaneMatch, len(matched))
	}

	return matched[0], nil
}

// A title identifies a thread only within its daemon. Any managed shell can
// run Codex, but a standalone host marker is valid only while its wrapper runs.
func paneThread(pane tmux.Pane) (source, string) {
	var s source

	switch {
	case pane.Dead:
		return source{}, ""
	case pane.Host != "" || pane.Terminal != "" || pane.Connection != "":
		if pane.Host == "" || pane.Connection == "" || zmx.Role(pane.Terminal) == "" {
			return source{}, ""
		}

		s = source{host: pane.Host, connection: pane.Connection}
	case pane.Command == "codex-remote" && pane.CodexRemoteHost != "":
		s = source{host: pane.CodexRemoteHost, connection: sshmux.CodexRemoteID}
	case pane.Command != "codex":
		return source{}, ""
	}

	title := pane.Title
	if i := strings.LastIndex(title, " | "); i >= 0 {
		title = title[i+3:]
	}

	if !titleID.MatchString(title) {
		return source{}, ""
	}

	return s, strings.TrimSuffix(title, "...")
}

func matchPanes(ids []string, panes []tmux.Pane) map[string][]string {
	matches := map[string][]string{}

	for _, pane := range panes {
		s, prefix := paneThread(pane)
		if prefix == "" {
			continue
		}

		var candidates []string

		for _, id := range ids {
			host, thread := splitID(id)
			if host == s.host && strings.HasPrefix(thread, prefix) {
				candidates = append(candidates, id)
			}
		}

		if len(candidates) == 1 && !slices.Contains(matches[candidates[0]], pane.ID) {
			id := candidates[0]
			matches[id] = append(matches[id], pane.ID)
		}
	}

	return matches
}
