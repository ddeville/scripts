package codex

import (
	"context"
	"maps"

	"github.com/ddeville/scripts/tools/internal/codex/asyncquestions"
)

// The app server exposes async questions on messages but has no active flag
// for unanswered ones. Replace this tracker when thread/read reports them.
// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L1876-L1882
type questionTracker struct {
	call  func(context.Context, string, any, any) error
	scans map[string]*questionScan
}

type questionScan struct {
	turnID, lastItem string
	questions        asyncquestions.Tracker
}

func newQuestionTracker(call func(context.Context, string, any, any) error) questionTracker {
	return questionTracker{call: call, scans: make(map[string]*questionScan)}
}

func (q *questionTracker) retain(loaded map[string]bool) {
	maps.DeleteFunc(q.scans, func(id string, _ *questionScan) bool { return !loaded[id] })
}

func (q *questionTracker) forget(id string) {
	delete(q.scans, id)
}

// A turn summary can retain an answered question and omit the reply. Follow
// the items of the current turn, resuming after the last one we processed.
func (q *questionTracker) hasPending(ctx context.Context, thread Thread) bool {
	id := thread.ID

	if thread.Status.Type != "active" || len(thread.Status.ActiveFlags) != 0 {
		q.forget(id)
		return false
	}

	var turns struct{ Data []struct{ ID, Status string } }

	err := q.call(ctx, "thread/turns/list", map[string]any{
		"threadId": id, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded",
	}, &turns)
	if err != nil || len(turns.Data) == 0 || turns.Data[0].Status != "inProgress" {
		q.forget(id)
		return false
	}

	turn := turns.Data[0]

	scan := q.scans[id]
	if scan == nil || scan.turnID != turn.ID {
		scan = &questionScan{turnID: turn.ID}
		q.scans[id] = scan
	}

	params := map[string]any{
		"threadId": id, "turnId": turn.ID, "sortDirection": "asc", "limit": 50, "deferImages": true,
		"deferOutput": map[string]bool{"commandExecution": true, "mcpToolCall": true},
	}
	if scan.lastItem != "" {
		params["cursor"] = map[string]string{"type": "item", "itemId": scan.lastItem}
	}

	for {
		var page struct {
			Data       []struct{ Item asyncquestions.Item }
			NextCursor string
		}

		if err := q.call(ctx, "thread/items/list", params, &page); err != nil {
			// History can be unavailable even when thread metadata is readable.
			q.forget(id)
			return false
		}

		for _, row := range page.Data {
			scan.lastItem = row.Item.ID
			scan.questions.Observe(row.Item)
		}

		if page.NextCursor == "" {
			return scan.questions.Pending()
		}

		params["cursor"] = page.NextCursor
	}
}
