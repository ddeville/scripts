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

//go:generate protoc --go_out=paths=source_relative:. --go-ttrpc_out=paths=source_relative:. bridge.proto

const (
	// SocketEnv names the stable Unix socket in the remote shell.
	SocketEnv = "TM_BRIDGE_SOCKET"
	timeout   = 5 * time.Second
)

// ErrUnavailable means the shell was started without a workstation bridge.
var ErrUnavailable = errors.New(SocketEnv + " is not set")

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

	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("connect to bridge: %w", err)
	}

	if err := setDeadline(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}

	client := ttrpc.NewClient(conn)

	return &Client{BridgeService: NewBridgeClient(client), Closer: client}, nil
}

// Listen serves the workstation end until the pane closes the returned server.
func Listen(ctx context.Context, path string) (io.Closer, error) {
	server, err := ttrpc.NewServer(ttrpc.WithServerHandshaker(handshaker{}))
	if err != nil {
		return nil, fmt.Errorf("create bridge server: %w", err)
	}

	RegisterBridgeService(server, service{})

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		return nil, fmt.Errorf("listen for bridge requests: %w", err)
	}

	go func() { _ = server.Serve(ctx, listener) }()

	return server, nil
}

// Bound connections even when a client never sends a complete RPC.
type handshaker struct{}

func (handshaker) Handshake(_ context.Context, conn net.Conn) (net.Conn, any, error) {
	return serverConn{conn}, nil, setDeadline(conn)
}

type serverConn struct{ net.Conn }

// ttrpc v1.2.10 logs a read timeout and waits for server shutdown. Treat
// the deadline as EOF so it releases this connection while the pane lives.
// https://github.com/containerd/ttrpc/blob/v1.2.10/server.go#L553-L567
// See https://github.com/containerd/ttrpc/pull/217 for the proposed fix.
func (c serverConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return n, io.EOF
	}

	return n, err //nolint:wrapcheck // Preserve io.EOF and the underlying connection errors.
}

func setDeadline(conn net.Conn) error {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("set bridge deadline: %w", err)
	}

	return nil
}

type service struct{}

func (service) Ping(context.Context, *PingRequest) (*PingResponse, error) {
	return &PingResponse{}, nil
}
