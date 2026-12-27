//nolint:testpackage // Drive pane discovery and individual workers without the user's tmux server.
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/ddeville/scripts/tools/internal/tmux"
)

func TestIndependentSources(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	m := NewMonitor()
	local := &worker{monitor: m}
	remote := &worker{monitor: m, source: source{host: "box"}, cancel: func() {}}
	m.workers[local.source] = local
	m.workers[remote.source] = remote

	local.update(&Snapshot{Agents: []Agent{{ID: "local", State: "idle"}}}, nil)

	first, err := m.Next(ctx, time.Time{}, true)
	if err != nil || !first.Pending || first.Counts["total"] != 1 {
		t.Fatalf("first result = %+v, %v", first, err)
	}

	remote.update(nil, net.ErrClosed)

	partial, err := m.Next(ctx, first.At, false)
	if err != nil || partial.Pending || partial.Err != nil || partial.Connection.Error == nil || partial.Counts["idle"] != 1 {
		t.Fatalf("healthy agents should survive a remote failure: %+v, %v", partial, err)
	}

	m.reconcile(ctx, map[source][]tmux.Pane{local.source: nil})
	remote.update(&Snapshot{Agents: []Agent{{ID: "box#late"}}}, nil)

	last, err := m.Next(ctx, partial.At, false)
	if err != nil || last.Connection.Error != nil || len(last.Agents) != 1 || last.Agents[0].ID != "local" {
		t.Fatalf("late result from removed host: %+v, %v", last, err)
	}

	if _, err := m.Details(ctx, "box#late"); !errors.Is(err, ErrPaneMatch) {
		t.Fatalf("unmanaged remote detail returned %v", err)
	}
}

func codexStream(t *testing.T) <-chan *websocket.Conn {
	t.Helper()

	const dir = "app-server-control"
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	addr := &net.UnixAddr{Name: filepath.Join(dir, "app-server-control.sock"), Net: "unix"}

	listener, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}

	var connected atomic.Bool

	stream := make(chan *websocket.Conn, 1)
	server := http.Server{
		ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if connected.Swap(true) {
				t.Error("monitor opened a second Codex connection")
				http.Error(w, "already connected", http.StatusConflict)

				return
			}

			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}

			stream <- conn
		}),
	}

	go func() { _ = server.Serve(listener) }()

	t.Cleanup(func() { _ = server.Close() })

	return stream
}

func TestMonitorReusesCodexStream(t *testing.T) {
	const id = "12345678-1234-1234-1234-123450000000"

	// Keep the Unix socket path short even on macOS.
	t.Chdir(t.TempDir())
	t.Setenv("CODEX_HOME", ".")

	stream := codexStream(t)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	m := NewMonitor()

	m.reconcile(ctx, sources([]tmux.Pane{{ID: "%1", Command: "codex", Title: id}}))
	defer m.wg.Wait()
	defer m.reconcile(ctx, nil)

	var conn *websocket.Conn

	select {
	case <-ctx.Done():
		t.Fatal("missing Codex connection")
	case conn = <-stream:
		defer func() { _ = conn.CloseNow() }()
	}

	reply := func(method string, result any) json.RawMessage {
		t.Helper()

		var req struct {
			ID     int
			Method string
			Params struct {
				ThreadID string          `json:"threadId"`
				Cursor   json.RawMessage `json:"cursor"`
			}
		}

		if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != method {
			t.Fatalf("expected %s, got %v, %v", method, req, err)
		}

		if (method == "thread/read" || method == "thread/turns/list" || method == "thread/items/list") && req.Params.ThreadID != id {
			t.Fatalf("%s requested thread %q, want %q", method, req.Params.ThreadID, id)
		}

		if result != nil {
			if err := wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "result": result}); err != nil {
				t.Fatal(err)
			}
		}

		return req.Params.Cursor
	}

	reply("initialize", struct{}{})
	reply("initialized", nil)

	readThread := func(state string) {
		t.Helper()
		reply("thread/read", map[string]any{"thread": map[string]any{"id": id, "status": map[string]string{"type": state}}})
	}

	reply("thread/loaded/list", map[string]any{"data": []string{id}})
	readThread("idle")

	first, err := m.Next(ctx, time.Time{}, false)
	if err != nil || first.Counts["idle"] != 1 {
		t.Fatalf("initial status = %+v, %v", first, err)
	}

	details := make(chan detailResult, 1)

	go func() {
		d, err := m.Details(ctx, id)
		details <- detailResult{d, err}
	}()

	readThread("idle")

	if err := wsjson.Write(ctx, conn, map[string]string{"method": "thread/status/changed"}); err != nil {
		t.Fatal(err)
	}

	reply("thread/turns/list", struct{}{})

	if got := <-details; got.err != nil || got.data.ID != id {
		t.Fatalf("details = %+v", got)
	}

	readActive := func() {
		t.Helper()
		reply("thread/loaded/list", map[string]any{"data": []string{id}})
		readThread("active")
		reply("thread/turns/list", json.RawMessage(`{"data":[{"id":"turn","status":"inProgress"}]}`))
	}

	answer := func(index int, question, value string) map[string]any {
		text := fmt.Sprintf(`<send_user_message_question_reply>[{"questionItemId":"[\"request_user_input_async\",\"ask\",%d]","question":%q,"answer":%q}]</send_user_message_question_reply>`, index, question, value)

		return map[string]any{"item": map[string]any{
			"id": value, "type": "userMessage", "content": []map[string]string{{"type": "text", "text": text}},
		}}
	}

	readActive()
	reply("thread/items/list", json.RawMessage(`{"data":[
		{"item":{"id":"ask","type":"agentMessage","delivery":"async","questions":[{"title":"Color?"},{"title":"Size?"}]}}
	],"nextCursor":"page2"}`))

	cursor := reply("thread/items/list", map[string]any{"data": []any{
		answer(0, "Color?", "blue"),
		json.RawMessage(`{"item":{"id":"work","type":"commandExecution"}}`),
	}})
	if string(cursor) != `"page2"` {
		t.Fatalf("page cursor = %s", cursor)
	}

	next, err := m.Next(ctx, first.At, false)
	if err != nil || next.Counts["question"] != 1 || next.Counts["attention"] != 1 {
		t.Fatalf("after one answer and more work = %+v, %v", next, err)
	}

	if err := wsjson.Write(ctx, conn, map[string]string{"method": "thread/status/changed"}); err != nil {
		t.Fatal(err)
	}

	readActive()

	cursor = reply("thread/items/list", map[string]any{"data": []any{answer(1, "Size?", "large")}})

	var anchor struct {
		Type   string `json:"type"`
		ItemID string `json:"itemId"`
	}
	if err := json.Unmarshal(cursor, &anchor); err != nil || anchor.Type != "item" || anchor.ItemID != "work" {
		t.Fatalf("expected to resume after work, got %s", cursor)
	}

	answered, err := m.Next(ctx, next.At, false)
	if err != nil || answered.Counts["working"] != 1 || answered.Counts["attention"] != 0 {
		t.Fatalf("after both answers = %+v, %v", answered, err)
	}

	m.reconcile(ctx, nil)

	if _, _, err := conn.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("expected prompt disconnect after last pane closed, got %v", err)
	}
}
