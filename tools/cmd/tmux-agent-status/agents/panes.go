package agents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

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

// Any managed shell can start Codex. The terminal's initial role and the
// session it happens to be in don't identify the foreground conversation.
func panePrefix(pane tmux.Pane) string {
	switch {
	case pane.Dead:
		return ""
	case pane.Host != "" || pane.Terminal != "" || pane.Connection != "":
		if pane.Host == "" || pane.Connection == "" || zmx.Role(pane.Terminal) == "" {
			return ""
		}
	case pane.Command != "codex":
		return ""
	}

	title := pane.Title
	if i := strings.LastIndex(title, " | "); i >= 0 {
		title = title[i+3:]
	}

	if !titleID.MatchString(title) {
		return ""
	}

	return strings.TrimSuffix(title, "...")
}

func matchPanes(ids []string, panes []tmux.Pane) map[string][]string {
	matches := map[string][]string{}

	for _, pane := range panes {
		prefix := panePrefix(pane)
		if prefix == "" {
			continue
		}

		var candidates []string

		for _, id := range ids {
			host, thread := splitID(id)
			if host == pane.Host && strings.HasPrefix(thread, prefix) {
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
