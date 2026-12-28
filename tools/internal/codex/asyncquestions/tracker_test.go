package asyncquestions_test

import (
	"encoding/json"
	"testing"

	"github.com/ddeville/scripts/tools/internal/codex/asyncquestions"
)

func userMessage(t *testing.T, text string) asyncquestions.Item {
	t.Helper()

	content, err := json.Marshal([]map[string]string{{"type": "text", "text": text}})
	if err != nil {
		t.Fatal(err)
	}

	return asyncquestions.Item{Type: "userMessage", Content: content}
}

// Mirror the TUI's IDE-wrapped answer to one of two identical questions.
// https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/tui/src/chatwidget/tests/questions_tests.rs#L1067-L1109
func TestReplyMatchesQuestionByIndex(t *testing.T) {
	t.Parallel()

	var tracker asyncquestions.Tracker

	tracker.Observe(asyncquestions.Item{ID: "ask", Type: "agentMessage", Delivery: "async", Questions: make([]struct{}, 2)})

	const (
		first  = `<send_user_message_question_reply>[{"questionItemId":"[\"request_user_input_async\",\"ask\",0]","question":"Which?","answer":"A"}]</send_user_message_question_reply>`
		second = `<send_user_message_question_reply>[{"questionItemId":"[\"request_user_input_async\",\"ask\",1]","question":"Which?","answer":"B"}]</send_user_message_question_reply>`
	)

	tracker.Observe(userMessage(t, "Quoted example: "+second))
	tracker.Observe(userMessage(t, first))

	if !tracker.Pending() {
		t.Fatal("the quoted example must not dismiss the second question")
	}

	tracker.Observe(userMessage(t, "# Context from my IDE setup:\n\n## Open tabs:\n- main.go\n\n## My request for Codex:\n"+second))

	if tracker.Pending() {
		t.Fatal("both questions have been answered")
	}
}

func TestLegacyReplyOnlyResolvesItsMessage(t *testing.T) {
	t.Parallel()

	var tracker asyncquestions.Tracker

	for _, id := range []string{"ask", "other"} {
		tracker.Observe(asyncquestions.Item{ID: id, Type: "agentMessage", Delivery: "async", Questions: make([]struct{}, 2)})
	}

	tracker.Observe(userMessage(t, `<send_user_message_question_reply>{"questionItemId":"ask","question":"Which?","answer":"B"}</send_user_message_question_reply>`))

	if !tracker.Pending() {
		t.Fatal("reply to ask also dismissed the other message")
	}

	tracker.Observe(userMessage(t, `<send_user_message_question_reply>{"questionItemId":"other","question":"Which?","answer":"A"}</send_user_message_question_reply>`))

	if tracker.Pending() {
		t.Fatal("legacy replies should dismiss every question in their respective messages")
	}
}
