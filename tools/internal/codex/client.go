// Package codex provides a client for the Codex app server.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// RPCError is an error returned by the app server.
type RPCError struct {
	Message string
}

func (e *RPCError) Error() string { return e.Message }

// Client sends sequential requests over an app-server connection.
type Client struct {
	conn      *websocket.Conn
	id        int
	replies   chan response
	changed   chan struct{}
	done      chan struct{}
	readErr   error
	questions map[string]*questionScan
}

type response struct {
	ID     int
	Method string
	Result json.RawMessage
	Error  *RPCError
}

// Connect opens the local daemon's control socket.
func Connect(ctx context.Context) (*Client, error) {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve Codex home: %w", err)
		}

		home = filepath.Join(userHome, ".codex")
	}

	socket := filepath.Join(home, "app-server-control", "app-server-control.sock")

	stream, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("connect to Codex: %w", err)
	}

	return ConnectStream(ctx, stream)
}

// ConnectStream takes ownership of a control socket or app-server proxy stream.
func ConnectStream(ctx context.Context, stream net.Conn) (*Client, error) {
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return stream, nil
	}}
	defer transport.CloseIdleConnections()

	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(dialCtx, "ws://localhost", &websocket.DialOptions{ //nolint:bodyclose // websocket.Dial owns and closes the response body.
		HTTPClient: &http.Client{
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	})
	if err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("connect to Codex: %w", err)
	}

	conn.SetReadLimit(16 << 20)
	client := &Client{
		conn: conn, replies: make(chan response, 1),
		changed: make(chan struct{}, 1), done: make(chan struct{}),
		questions: make(map[string]*questionScan),
	}

	go client.receive(ctx)

	err = client.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "tmux_agent_status", "version": "1.0.0"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, nil)
	if err == nil {
		err = wsjson.Write(ctx, conn, map[string]any{"method": "initialized"})
	}

	if err != nil {
		_ = conn.CloseNow()
		return nil, fmt.Errorf("initialize Codex connection: %w", err)
	}

	return client, nil
}

// Close releases the connection without waiting for a closing handshake.
func (c *Client) Close() { _ = c.conn.CloseNow() }

// Changed coalesces notifications that invalidate the conversation list.
func (c *Client) Changed() <-chan struct{} { return c.changed }

// Done closes when the app server disconnects, including between requests.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err reports the reason Done closed.
func (c *Client) Err() error {
	<-c.done
	return c.readErr
}

func (c *Client) receive(ctx context.Context) {
	defer close(c.done)

	for {
		var msg response
		if err := wsjson.Read(ctx, c.conn, &msg); err != nil {
			c.readErr = fmt.Errorf("read Codex stream: %w", err)
			return
		}

		switch msg.Method {
		case "":
			select {
			case c.replies <- msg:
			default:
				c.readErr = fmt.Errorf("%w: unexpected extra Codex reply", os.ErrInvalid)
				return
			}
		case "thread/started", "thread/closed", "thread/archived", "thread/deleted",
			"thread/status/changed", "thread/readState/changed", "thread/name/updated":
			select {
			case c.changed <- struct{}{}:
			default:
			}
		}
	}
}

func (c *Client) call(ctx context.Context, method string, params any, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	c.id++
	if err := wsjson.Write(ctx, c.conn, map[string]any{
		"id": c.id, "method": method, "params": params,
	}); err != nil {
		return fmt.Errorf("send %s: %w", method, err)
	}

	select {
	case <-ctx.Done():
		c.Close()
		return fmt.Errorf("receive %s: %w", method, ctx.Err())
	case <-c.done:
		return c.readErr
	case reply := <-c.replies:
		if reply.ID != c.id {
			return fmt.Errorf("%w: incorrect reply ID for %s", os.ErrInvalid, method)
		}

		if reply.Error != nil {
			return reply.Error
		}

		if result == nil {
			return nil
		}

		if err := json.Unmarshal(reply.Result, result); err != nil {
			return fmt.Errorf("decode %s: %w", method, err)
		}

		return nil
	}
}

// LoadedIDs lists the threads currently loaded by the app server.
func (c *Client) LoadedIDs(ctx context.Context) ([]string, error) {
	ids := []string{}
	seen := map[string]bool{}

	var cursor *string

	for {
		var page struct {
			Data       []string
			NextCursor *string
		}

		err := c.call(ctx, "thread/loaded/list", map[string]any{"cursor": cursor, "limit": 100}, &page)
		if err != nil {
			return nil, err
		}

		for _, id := range page.Data {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}

		cursor = page.NextCursor
		if cursor == nil || *cursor == "" {
			break
		}
	}

	maps.DeleteFunc(c.questions, func(id string, _ *questionScan) bool { return !seen[id] })

	return ids, nil
}

// Thread contains the metadata used to describe an agent.
type Thread struct {
	ID, Name, AgentNickname, Cwd, Preview string
	ParentThreadID, Model                 *string
	UpdatedAt                             *int64
	Status                                struct {
		Type        string
		ActiveFlags []string
	}
}

// ReadResult includes thread metadata and unread state.
type ReadResult struct {
	PendingQuestions bool `json:"-"`
	Thread           Thread
	ReadState        *struct {
		FirstUnread *struct{ Type string }
	}
}

// ReadThread reads metadata and checks running turns for unanswered questions.
func (c *Client) ReadThread(ctx context.Context, id string) (ReadResult, error) {
	var result ReadResult

	err := c.call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": false}, &result)
	if err == nil && result.Thread.ID != id {
		return ReadResult{}, fmt.Errorf("%w: Codex returned a different thread", os.ErrInvalid)
	}

	if status := result.Thread.Status; err == nil && status.Type == "active" && len(status.ActiveFlags) == 0 {
		result.PendingQuestions = c.hasPendingQuestions(ctx, id)
	} else {
		delete(c.questions, id)
	}

	return result, err
}

// History contains the latest turn and its most recent items.
type History struct {
	LatestTurn  json.RawMessage   `json:"latest_turn"`
	RecentItems []json.RawMessage `json:"recent_items"`
}

// ReadHistory reads recent activity, retaining the latest turn if its items cannot be read.
func (c *Client) ReadHistory(ctx context.Context, id string) (History, error) {
	data := History{RecentItems: []json.RawMessage{}}

	var turns struct{ Data []json.RawMessage }

	err := c.call(ctx, "thread/turns/list", map[string]any{
		"threadId": id, "limit": 1, "sortDirection": "desc", "itemsView": "summary",
	}, &turns)
	// A new thread already has a path, but Codex creates its history only
	// after the first prompt. This shares the generic invalid-request code.
	if rpc, ok := errors.AsType[*RPCError](err); ok && strings.HasSuffix(rpc.Message, "thread/turns/list is unavailable before first user message") {
		return data, nil
	}

	if err != nil || len(turns.Data) == 0 {
		return data, err
	}

	data.LatestTurn = turns.Data[0]

	var turn struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data.LatestTurn, &turn); err != nil {
		return data, fmt.Errorf("decode latest turn: %w", err)
	}

	var items struct{ Data []json.RawMessage }

	err = c.call(ctx, "thread/items/list", map[string]any{
		"threadId": id, "turnId": turn.ID, "limit": 6, "sortDirection": "desc",
	}, &items)
	if err == nil && items.Data != nil {
		data.RecentItems = items.Data
	}

	return data, err
}
