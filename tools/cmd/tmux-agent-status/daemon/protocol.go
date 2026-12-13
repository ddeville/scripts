package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
)

var (
	errMonitor   = errors.New("agent monitor")
	errReplacing = errors.New("replacing agent monitor")
	negotiated   atomic.Bool
)

type request struct {
	RequireVersion string    `json:"require_version,omitempty"`
	After          time.Time `json:"after"`
	Partial        bool      `json:"partial"`
	Detail         string    `json:"detail"`
}

// Carry private picker metadata separately to keep status --watch JSON stable.
type response struct {
	Version  string           `json:"version"`
	Data     *agents.Snapshot `json:"data,omitempty"`
	At       time.Time        `json:"at,omitzero"`
	Pending  bool             `json:"pending,omitempty"`
	Sessions []int            `json:"sessions,omitempty"`
	Details  *agents.Details  `json:"details,omitempty"`
	Error    string           `json:"error,omitempty"`
}

// Snapshot reads the shared view, optionally waiting for a change since after.
func Snapshot(ctx context.Context, after time.Time, partial bool) agents.Snapshot {
	reply, err := send(ctx, request{After: after, Partial: partial})
	if err != nil {
		return agents.Unavailable(err)
	}

	data := reply.Data
	if data == nil || len(data.Agents) != len(reply.Sessions) {
		return agents.Unavailable(fmt.Errorf("%w: invalid agent snapshot", os.ErrInvalid))
	}

	data.At, data.Pending = reply.At, reply.Pending
	if data.Connection.Status == "unavailable" && data.Connection.Error != nil {
		data.Err = fmt.Errorf("%w: %s", errMonitor, *data.Connection.Error)
	}

	for i, session := range reply.Sessions {
		data.Agents[i].SessionNumber = session
	}

	return *data
}

// ReadDetails uses the same connection as status for the selected destination.
func ReadDetails(ctx context.Context, id string) (agents.Details, error) {
	reply, err := send(ctx, request{Detail: id})
	if err != nil {
		return agents.Details{}, err
	}

	if reply.Details == nil {
		return agents.Details{}, fmt.Errorf("%w: missing thread details", os.ErrInvalid)
	}

	return *reply.Details, nil
}

func send(ctx context.Context, req request) (response, error) {
	// Only a fresh client can replace the daemon. An existing --watch or
	// open picker must not undo an upgrade initiated by a newer client.
	if !negotiated.Load() {
		req.RequireVersion = version()
	}

	reply, err := exchange(ctx, req)
	// Another client may have initiated replacement on a concurrent request.
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, errReplacing) {
		reply, err = exchange(ctx, req)
	}

	if err != nil {
		return response{}, err
	}

	negotiated.Store(true)

	if reply.Error != "" {
		return response{}, fmt.Errorf("%w: %s", errMonitor, reply.Error)
	}

	return reply, nil
}

func exchange(ctx context.Context, req request) (response, error) {
	conn, err := connect(ctx)
	if err != nil {
		return response{}, err
	}
	defer func() { _ = conn.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	return roundTrip(conn, req)
}

func roundTrip(conn net.Conn, req request) (response, error) {
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return response{}, fmt.Errorf("send agent request: %w", err)
	}

	var reply response
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		return response{}, fmt.Errorf("receive agent response: %w", err)
	}

	if req.RequireVersion != "" && reply.Version != "" && reply.Version != req.RequireVersion {
		// EOF after a mismatch means the monitor released its SSH channels
		// and unlinked the listener. The usual startup lock elects a successor.
		if _, err := io.Copy(io.Discard, conn); err != nil {
			return response{}, fmt.Errorf("wait for agent monitor shutdown: %w", err)
		}

		return response{}, errReplacing
	}

	return reply, nil
}

// Serve accepts the listening socket passed by the first client on fd 3.
func Serve(ctx context.Context, server string) error {
	build := version()

	stopped := make(chan struct{})
	defer close(stopped)

	file := os.NewFile(3, "agent-status")
	listener, err := net.FileListener(file)
	_ = file.Close()

	if err != nil {
		return fmt.Errorf("inherit status socket: %w", err)
	}

	defer func() { _ = listener.Close() }()

	socket, ok := listener.(*net.UnixListener)
	if !ok {
		return fmt.Errorf("%w: expected a Unix socket", os.ErrInvalid)
	}

	socket.SetUnlinkOnClose(true)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stop := func() {
		cancel()
		<-stopped
	}

	monitor := agents.NewMonitor()

	go func() {
		defer cancel()

		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go handle(ctx, conn, monitor, build, stop)
		}
	}()

	if err := monitor.Run(ctx, server); err != nil {
		return fmt.Errorf("monitor tmux: %w", err)
	}

	return nil
}

func handle(ctx context.Context, conn net.Conn, m *agents.Monitor, build string, stop func()) {
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)

	var req request
	if json.NewDecoder(conn).Decode(&req) != nil {
		return
	}

	reply := response{Version: build}
	if req.RequireVersion != "" && req.RequireVersion != build {
		if err := json.NewEncoder(conn).Encode(reply); err != nil {
			return
		}

		stop()

		return
	}

	if req.Detail != "" {
		// Drop queued history requests when the selection changes.
		go func() {
			var b [1]byte

			_, _ = conn.Read(b[:])

			cancel()
		}()

		data, err := m.Details(ctx, req.Detail)
		if err != nil {
			reply.Error = err.Error()
		} else {
			reply.Details = &data
		}
	} else {
		data, err := m.Next(ctx, req.After, req.Partial)
		if err != nil {
			return
		}

		reply.Data, reply.At, reply.Pending = &data, data.At, data.Pending
		for _, a := range data.Agents {
			reply.Sessions = append(reply.Sessions, a.SessionNumber)
		}
	}

	_ = json.NewEncoder(conn).Encode(reply) //nolint:errchkjson // A client may close the picker before the reply arrives.
}
