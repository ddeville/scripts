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
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/config"
	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/notifications"
)

var (
	// ErrVersionChanged tells a long-lived client to yield to the installed build.
	ErrVersionChanged = errors.New("agent monitor updated, reopen the picker")
	errMonitor        = errors.New("agent monitor")
	errReplacing      = errors.New("replacing agent monitor")
	attempted         atomic.Bool
)

// Exchange build stamps before either side decodes a build-specific message.
type hello struct {
	Version string `json:"version"`
	Replace bool   `json:"replace,omitempty"`
}

// Only the first attempt can replace a daemon. A watcher can outlive a
// binary upgrade while waiting for tmux to start.
func clientHello() hello {
	return hello{Version: version(), Replace: !attempted.Swap(true)}
}

type request struct {
	Snapshot *snapshotRequest `json:"snapshot,omitempty"`
	Detail   string           `json:"detail,omitempty"`
	Reload   bool             `json:"reload,omitempty"`
}

type snapshotRequest struct {
	After   time.Time `json:"after,omitzero"`
	Partial bool      `json:"partial,omitempty"`
}

type response struct {
	Snapshot *wireSnapshot   `json:"snapshot,omitempty"`
	Detail   *agents.Details `json:"detail,omitempty"`
	Reloaded bool            `json:"reloaded,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func (r response) matches(req request) bool {
	if r.Error != "" {
		return r.Snapshot == nil && r.Detail == nil && !r.Reloaded
	}

	if req.Reload || r.Reloaded {
		return req.Reload && r.Reloaded && r.Snapshot == nil && r.Detail == nil
	}

	if req.Snapshot != nil {
		return r.Snapshot != nil && r.Detail == nil
	}

	return r.Snapshot == nil && r.Detail != nil && r.Detail.ID == req.Detail
}

// Reload applies the configuration without interrupting the monitor's connections.
func Reload(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	_, err := send(ctx, request{Reload: true})

	return err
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
	reply, err := exchange(ctx, req)
	// Another client may have initiated replacement on a concurrent request.
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, errReplacing) {
		reply, err = exchange(ctx, req)
	}

	if err != nil {
		return response{}, err
	}

	if reply.Error != "" {
		return response{}, fmt.Errorf("%w: %s", errMonitor, reply.Error)
	}

	return reply, nil
}

func exchange(ctx context.Context, req request) (response, error) {
	client := clientHello()

	conn, err := connect(ctx)
	if err != nil {
		return response{}, err
	}
	defer func() { _ = conn.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	return roundTrip(conn, client, req)
}

func roundTrip(conn net.Conn, client hello, req request) (response, error) {
	encoder := json.NewEncoder(conn)
	decoder := json.NewDecoder(conn)
	decoder.DisallowUnknownFields()

	if err := encoder.Encode(client); err != nil {
		return response{}, fmt.Errorf("send client version: %w", err)
	}

	var server hello
	if err := decoder.Decode(&server); err != nil {
		return response{}, fmt.Errorf("receive monitor version: %w", err)
	}

	if server.Version == "" {
		return response{}, fmt.Errorf("%w: missing build version", errMonitor)
	}

	if server.Version != client.Version {
		if !client.Replace {
			return response{}, ErrVersionChanged
		}

		// EOF after a mismatch means the monitor released its SSH channels
		// and unlinked the listener. The usual startup lock elects a successor.
		if _, err := io.Copy(io.Discard, conn); err != nil {
			return response{}, fmt.Errorf("wait for agent monitor shutdown: %w", err)
		}

		return response{}, errReplacing
	}

	if err := encoder.Encode(req); err != nil {
		return response{}, fmt.Errorf("send agent request: %w", err)
	}

	var reply response
	if err := decoder.Decode(&reply); err != nil {
		return response{}, fmt.Errorf("receive agent response: %w", err)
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

	configure, stopNotifications := notifications.Start(ctx, monitor, server)
	defer stopNotifications()

	reload := func() error {
		cfg, err := config.Load()
		if err != nil {
			return fmt.Errorf("reload config: %w", err)
		}

		configure(cfg.Notifications)

		return nil
	}

	// A broken notification config must not disable the picker. The reload
	// command in tmux.conf reports errors to the user.
	_ = reload()

	go func() {
		defer cancel()

		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go handle(ctx, conn, monitor, build, stop, reload)
		}
	}()

	if err := monitor.Run(ctx, server); err != nil {
		return fmt.Errorf("monitor tmux: %w", err)
	}

	return nil
}

func handle(ctx context.Context, conn net.Conn, m *agents.Monitor, build string, stop func(), reload func() error) {
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)

	encoder := json.NewEncoder(conn)
	decoder := json.NewDecoder(conn)
	decoder.DisallowUnknownFields()

	var client hello
	if err := decoder.Decode(&client); err != nil || client.Version == "" {
		return
	}

	if err := encoder.Encode(hello{Version: build}); err != nil {
		return
	}

	if client.Version != build {
		if client.Replace {
			stop()
		}

		return
	}

	var (
		req   request
		reply response
	)

	err := decoder.Decode(&req)
	switch {
	case err != nil || !req.valid():
		reply.Error = "expected one snapshot, detail, or reload request"
	case req.Reload:
		if err := reload(); err != nil {
			reply.Error = err.Error()
		} else {
			reply.Reloaded = true
		}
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

	_ = encoder.Encode(reply) //nolint:errchkjson // A client can disconnect while waiting for a snapshot.
}

func (req request) valid() bool {
	if req.Reload {
		return req.Snapshot == nil && req.Detail == ""
	}

	return (req.Snapshot != nil) != (req.Detail != "")
}
