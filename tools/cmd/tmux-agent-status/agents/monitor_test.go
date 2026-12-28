//nolint:testpackage // Drive pane discovery and individual workers without the user's tmux server.
package agents

import (
	"context"
	"encoding/json"
	"errors"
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

	reply := func(method string, result any) any {
		t.Helper()

		var req struct {
			ID     int
			Method string
			Params struct {
				ThreadID string `json:"threadId"`
				Cursor   any    `json:"cursor"`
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

	var after time.Time

	checkStatus := func(state string, attention int) {
		t.Helper()

		next, err := m.Next(ctx, after, false)
		if err != nil || next.Counts[state] != 1 || next.Counts["attention"] != attention {
			t.Fatalf("want %s with attention=%d, got %v, %v", state, attention, next.Counts, err)
		}

		after = next.At
	}

	reply("thread/loaded/list", map[string]any{"data": []string{id}})
	readThread("idle")
	checkStatus("idle", 0)

	details := make(chan detailResult, 1)

	go func() {
		d, err := m.Details(ctx, id)
		details <- detailResult{d, err}
	}()

	readThread("idle")

	notify := func() {
		t.Helper()

		if err := wsjson.Write(ctx, conn, map[string]string{"method": "thread/status/changed"}); err != nil {
			t.Fatal(err)
		}
	}

	notify()
	reply("thread/turns/list", struct{}{})

	if got := <-details; got.err != nil || got.data.ID != id {
		t.Fatalf("details = %+v", got)
	}

	readActive := func(turn string) {
		t.Helper()
		reply("thread/loaded/list", map[string]any{"data": []string{id}})
		readThread("active")
		reply("thread/turns/list", map[string]any{"data": []map[string]string{{"id": turn, "status": "inProgress"}}})
	}

	readActive("first")
	reply("thread/items/list", json.RawMessage(`{"data":[
		{"item":{"id":"ask","type":"agentMessage","delivery":"async","questions":[{"title":"Color?"}]}}
	],"nextCursor":"page2"}`))

	cursor := reply("thread/items/list", json.RawMessage(`{"data":[{"item":{"id":"work","type":"commandExecution"}}]}`))
	if cursor != "page2" {
		t.Fatalf("page cursor = %v, want page2", cursor)
	}

	checkStatus("question", 1)

	// A refresh with no new items must preserve the pending question.
	notify()
	readActive("first")

	cursor = reply("thread/items/list", json.RawMessage(`{"data":[]}`))

	anchor, ok := cursor.(map[string]any)
	if !ok || anchor["type"] != "item" || anchor["itemId"] != "work" {
		t.Fatalf("expected to resume after work, got %v", cursor)
	}

	checkStatus("question", 1)

	// A turn can end and a new one start between polls.
	notify()
	readActive("second")

	if cursor := reply("thread/items/list", json.RawMessage(`{"data":[]}`)); cursor != nil {
		t.Fatalf("new turn reused previous cursor %v", cursor)
	}

	checkStatus("working", 0)

	m.reconcile(ctx, nil)

	if _, _, err := conn.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("expected prompt disconnect after last pane closed, got %v", err)
	}
}
