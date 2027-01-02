// Package bridge connects commands in a remote terminal to its workstation.
//
//nolint:godoclint // protoc-gen-go-ttrpc also attaches its generated header to the package.
package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/containerd/ttrpc"
)

//go:generate protoc --experimental_allow_proto3_optional --go_out=paths=source_relative:. --go-ttrpc_out=paths=source_relative:. bridge.proto

const (
	// SocketEnv names the stable Unix socket in the remote shell.
	SocketEnv      = "TM_BRIDGE_SOCKET"
	connectTimeout = 5 * time.Second
	// Workspace startup can take 50 seconds, plus SSH cleanup.
	requestTimeout = time.Minute
)

// ErrUnavailable means the shell was started without a workstation bridge.
var ErrUnavailable = errors.New(SocketEnv + " is not set")

// Configured reports whether this terminal was given a workstation socket.
func Configured() bool { return os.Getenv(SocketEnv) != "" }

// Client is a short-lived connection to the current pane wrapper.
type Client struct {
	BridgeService
	io.Closer
}

// Dial opens a client for one operation. Dial again for the next operation
// so a long-lived shell follows the socket across SSH reconnects.
func Dial(ctx context.Context) (*Client, error) {
	path := os.Getenv(SocketEnv)
	if path == "" {
		return nil, ErrUnavailable
	}

	conn, err := (&net.Dialer{Timeout: connectTimeout}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("connect to bridge: %w", err)
	}

	if err := setDeadline(conn, requestTimeout); err != nil {
		_ = conn.Close()
		return nil, err
	}

	client := ttrpc.NewClient(conn)

	return &Client{BridgeService: NewBridgeClient(client), Closer: client}, nil
}

// OpenWorkspace asks the originating pane to open a session on its workstation.
// A nil thread resumes, an empty thread opens the fork picker.
func OpenWorkspace(ctx context.Context, path string, fork *string, switchClient bool) (string, error) {
	client, err := Dial(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = client.Close() }()

	reply, err := client.OpenWorkspace(ctx, &OpenWorkspaceRequest{
		Path: path, ForkThreadId: fork, SwitchClient: switchClient,
	})
	if err != nil {
		return "", fmt.Errorf("open workstation session: %w", err)
	}

	return reply.GetSessionId(), nil
}

// TerminalPrefixes asks the workstation which workspaces belong to this checkout.
func TerminalPrefixes(ctx context.Context, path string) ([]string, error) {
	client, err := Dial(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	reply, err := client.LookupWorkspace(ctx, &LookupWorkspaceRequest{Path: path})
	if err != nil {
		return nil, fmt.Errorf("look up workstation sessions: %w", err)
	}

	return reply.GetTerminalPrefixes(), nil
}

// Listen serves the workstation end until the pane closes the returned server.
func Listen(ctx context.Context, path string, service BridgeService) (io.Closer, error) {
	server, err := ttrpc.NewServer(ttrpc.WithServerHandshaker(handshaker{}))
	if err != nil {
		return nil, fmt.Errorf("create bridge server: %w", err)
	}

	RegisterBridgeService(server, service)

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		return nil, fmt.Errorf("listen for bridge requests: %w", err)
	}

	go func() { _ = server.Serve(ctx, listener) }()

	return server, nil
}

// Give idle peers a short deadline, then allow one bounded request.
type handshaker struct{}

func (handshaker) Handshake(_ context.Context, conn net.Conn) (net.Conn, any, error) {
	return &serverConn{Conn: conn}, nil, setDeadline(conn, connectTimeout)
}

type serverConn struct {
	net.Conn

	started bool
}

// ttrpc v1.2.10 logs a read timeout and waits for server shutdown. Treat
// the deadline as EOF so it releases this connection while the pane lives.
// https://github.com/containerd/ttrpc/blob/v1.2.10/server.go#L553-L567
// See https://github.com/containerd/ttrpc/pull/217 for the proposed fix.
func (c *serverConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return n, io.EOF
	}

	if !c.started && n > 0 && err == nil {
		c.started = true
		err = setDeadline(c.Conn, requestTimeout)
	}

	return n, err
}

func setDeadline(conn net.Conn, timeout time.Duration) error {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("set bridge deadline: %w", err)
	}

	return nil
}
