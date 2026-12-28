//nolint:testpackage // Exercise the Codex reply format without an app server.
package codex

import (
	"encoding/json"
	"testing"
)

// Mirror the TUI's IDE-wrapped answer to one of two identical questions.
// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/tui/src/chatwidget/tests/questions_tests.rs#L1067-L1109
func TestQuestionReplies(t *testing.T) {
	t.Parallel()

	pending := make(pendingQuestions)
	pending.observe(questionItem{ID: "ask", Type: "agentMessage", Delivery: "async", Questions: make([]struct{}, 2)})

	send := func(text string) {
		t.Helper()

		content, err := json.Marshal([]map[string]string{{"type": "text", "text": text}})
		if err != nil {
			t.Fatal(err)
		}

		pending.observe(questionItem{Type: "userMessage", Content: content})
	}

	const reply = `<send_user_message_question_reply>[{"questionItemId":"[\"request_user_input_async\",\"ask\",0]","question":"Which?","answer":"A"}]</send_user_message_question_reply>`

	send("Quoted example: " + reply)

	if len(pending) != 2 {
		t.Fatal("quoting an answer dismissed a question")
	}

	send("# Context from my IDE setup:\n\n## Open tabs:\n- main.go\n\n## My request for Codex:\n" + reply)

	if len(pending) != 1 || pending[`["request_user_input_async","ask",1]`] != "ask" {
		t.Fatalf("expected only the second question to remain, got %v", pending)
	}

	send(`<send_user_message_question_reply>{"questionItemId":"ask","question":"Which?","answer":"B"}</send_user_message_question_reply>`)

	if len(pending) != 0 {
		t.Fatalf("legacy message-level answer left %v", pending)
	}
}
