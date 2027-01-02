package bridge_test

import (
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/ddeville/scripts/tools/internal/session/bridge"
)

// An interrupted client can connect without sending a request. Its socket
// must close before the long-lived pane exits, even with ttrpc still serving.
func TestIdleConnectionCloses(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "bridge")

	server, err := bridge.Listen(t.Context(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}

	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected the bridge to close the idle connection, got %v", err)
	}
}
