// Package asyncquestions matches Codex async questions with replies in turn history.
package asyncquestions

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// Item is the subset of a Codex thread item needed to match questions and answers.
// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server-protocol/src/protocol/v2/item.rs#L326-L354
type Item struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Delivery  string          `json:"delivery"`
	Questions []struct{}      `json:"questions"`
	Content   json.RawMessage `json:"content"`
}

// Tracker tracks unanswered questions in a single turn. Its zero value is ready to use.
type Tracker struct {
	pending map[string]string // Question ID to originating message ID.
}

// Pending reports whether any observed question still needs an answer.
func (t *Tracker) Pending() bool { return len(t.pending) > 0 }

// Observe processes one item. Feed items once each, in chronological order.
func (t *Tracker) Observe(item Item) {
	switch item.Type {
	case "agentMessage":
		if item.Delivery != "async" || len(item.Questions) == 0 {
			return
		}

		if t.pending == nil {
			t.pending = make(map[string]string)
		}

		// The TUI and desktop identify each question by its position in the message.
		// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/tui/src/bottom_pane/async_questions/state.rs#L20-L27
		for i := range item.Questions {
			key := fmt.Sprintf(`["request_user_input_async",%q,%d]`, item.ID, i)
			t.pending[key] = item.ID
		}
	case "userMessage":
		if t.Pending() {
			t.resolve(item.Content)
		}
	}
}

// Codex accepts a single reply or an array, optionally after IDE context.
// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/tui/src/async_question_reply.rs#L10-L39
// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/context-fragments/src/answered_question.rs#L77-L90
func (t *Tracker) resolve(content json.RawMessage) {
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
		// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/tui/src/bottom_pane/async_questions/state.rs#L167-L174
		maps.DeleteFunc(t.pending, func(key, message string) bool {
			return reply.QuestionItemID == key || reply.QuestionItemID == message
		})
	}
}
