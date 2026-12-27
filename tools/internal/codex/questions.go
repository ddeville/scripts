package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// Async questions leave the thread active. Track the turn's items because a
// turn summary can retain an answered question and omit its reply.
type questionScan struct {
	turnID, lastItem string
	pending          map[string]string // Question ID to originating message ID.
}

type questionItem struct {
	ID, Type, Delivery string
	Questions          []struct{}
	Content            json.RawMessage
}

func (c *Client) hasPendingQuestions(ctx context.Context, id string) bool {
	var turns struct{ Data []struct{ ID, Status string } }

	err := c.call(ctx, "thread/turns/list", map[string]any{
		"threadId": id, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded",
	}, &turns)
	if err != nil || len(turns.Data) == 0 || turns.Data[0].Status != "inProgress" {
		delete(c.questions, id)
		return false
	}

	turn := turns.Data[0]

	scan := c.questions[id]
	if scan == nil || scan.turnID != turn.ID {
		scan = &questionScan{turnID: turn.ID, pending: make(map[string]string)}
		c.questions[id] = scan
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
			Data       []struct{ Item questionItem }
			NextCursor string
		}

		if err := c.call(ctx, "thread/items/list", params, &page); err != nil {
			// History can be unavailable even when thread metadata is readable.
			delete(c.questions, id)
			return false
		}

		for _, row := range page.Data {
			scan.observe(row.Item)
		}

		if page.NextCursor == "" {
			return len(scan.pending) > 0
		}

		params["cursor"] = page.NextCursor
	}
}

func (s *questionScan) observe(item questionItem) {
	s.lastItem = item.ID

	switch item.Type {
	case "agentMessage":
		if item.Delivery == "async" {
			for i := range item.Questions {
				key := fmt.Sprintf(`["request_user_input_async",%q,%d]`, item.ID, i)
				s.pending[key] = item.ID
			}
		}
	case "userMessage":
		if len(s.pending) > 0 {
			s.resolve(item.Content)
		}
	}
}

func (s *questionScan) resolve(content json.RawMessage) {
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return
	}

	var text string

	for _, part := range parts {
		switch part.Type {
		case "skill", "mention":
			continue
		case "text":
			if text != "" {
				return
			}

			text = strings.TrimSpace(part.Text)
		default:
			return
		}
	}

	const marker = "\n## My request for Codex:\n"
	if strings.HasPrefix(text, "# Context from my IDE setup:\n") {
		if i := strings.LastIndex(text, marker); i >= 0 {
			text = strings.TrimSpace(text[i+len(marker):])
		}
	}

	body, start := strings.CutPrefix(text, "<send_user_message_question_reply>")

	body, end := strings.CutSuffix(body, "</send_user_message_question_reply>")
	if !start || !end {
		return
	}

	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "{") {
		body = "[" + body + "]"
	}

	var replies []struct {
		QuestionItemID string  `json:"questionItemId"`
		Question       *string `json:"question"`
		Answer         *string `json:"answer"`
	}
	if json.Unmarshal([]byte(body), &replies) != nil {
		return
	}

	for _, reply := range replies {
		if reply.Question == nil || reply.Answer == nil {
			continue
		}

		// Older desktop replies identify the whole message.
		maps.DeleteFunc(s.pending, func(key, message string) bool {
			return reply.QuestionItemID == key || reply.QuestionItemID == message
		})
	}
}
