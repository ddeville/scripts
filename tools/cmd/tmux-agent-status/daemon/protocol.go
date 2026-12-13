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

// Each request selects one operation. A successful response carries the
// corresponding result, with the build stamp shared by every response.
type request struct {
	RequireVersion string           `json:"require_version,omitempty"`
	Snapshot       *snapshotRequest `json:"snapshot,omitempty"`
	Detail         string           `json:"detail,omitempty"`
}

type snapshotRequest struct {
	After   time.Time `json:"after,omitzero"`
	Partial bool      `json:"partial,omitempty"`
}

type response struct {
	Version  string          `json:"version"`
	Snapshot *wireSnapshot   `json:"snapshot,omitempty"`
	Detail   *agents.Details `json:"detail,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func (r response) matches(req request) bool {
	if r.Error != "" {
		return r.Snapshot == nil && r.Detail == nil
	}

	if req.Snapshot != nil {
		return r.Snapshot != nil && r.Detail == nil
	}

	return r.Snapshot == nil && r.Detail != nil && r.Detail.ID == req.Detail
}

// Snapshot reads the shared view, optionally waiting for a change since after.
func Snapshot(ctx context.Context, after time.Time, partial bool) agents.Snapshot {
	reply, err := send(ctx, request{Snapshot: &snapshotRequest{After: after, Partial: partial}})
	if err != nil {
		return agents.Unavailable(err)
	}

	return reply.Snapshot.decode()
}

// ReadDetails uses the same connection as status for the selected destination.
func ReadDetails(ctx context.Context, id string) (agents.Details, error) {
	reply, err := send(ctx, request{Detail: id})
	if err != nil {
		return agents.Details{}, err
	}

	return *reply.Detail, nil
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

	decoder := json.NewDecoder(conn)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&reply); err != nil {
		return response{}, fmt.Errorf("receive agent response: %w", err)
	}

	if reply.Version == "" {
		return response{}, fmt.Errorf("%w: missing build version", errMonitor)
	}

	if req.RequireVersion != "" && reply.Version != req.RequireVersion && reply.Error == "" {
		if reply.Snapshot != nil || reply.Detail != nil {
			return response{}, fmt.Errorf("%w: unexpected data from a different build", errMonitor)
		}

		// EOF after a mismatch means the monitor released its SSH channels
		// and unlinked the listener. The usual startup lock elects a successor.
		if _, err := io.Copy(io.Discard, conn); err != nil {
			return response{}, fmt.Errorf("wait for agent monitor shutdown: %w", err)
		}

		return response{}, errReplacing
	}

	if !reply.matches(req) {
		return response{}, fmt.Errorf("%w: response does not match request", errMonitor)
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

	decoder := json.NewDecoder(conn)
	decoder.DisallowUnknownFields()

	reply := response{Version: build}
	replace := false

	err := decoder.Decode(&req)
	switch {
	case err != nil || (req.Snapshot != nil) == (req.Detail != ""):
		reply.Error = "expected one snapshot or detail request"
	case req.RequireVersion != "" && req.RequireVersion != build:
		replace = true
	case req.Detail != "":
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
			reply.Detail = &data
		}
	default:
		data, err := m.Next(ctx, req.Snapshot.After, req.Snapshot.Partial)
		if err != nil {
			return
		}

		reply.Snapshot = snapshotForWire(data)
	}

	if err := json.NewEncoder(conn).Encode(reply); err != nil {
		return
	}

	if replace {
		stop()
	}
}
