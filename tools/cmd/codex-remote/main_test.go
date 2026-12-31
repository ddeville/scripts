package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
)

func TestReconnectAfterNetworkOutage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("LINK", filepath.Join(dir, "link"))

	// The first proxy loses the connection. The next attempt to start a
	// master fails while offline. Only the following attempt can succeed.
	const ssh = `#!/bin/sh
state=
if [ -f "$LINK" ]; then read -r state < "$LINK"; fi
case " $* " in
  *" -O check "*) exit 1 ;;
  *" -fN "*)
    if [ "$state" = offline ]; then
      echo available > "$LINK"
      exit 255
    fi
    echo connected > "$LINK" ;;
  *"app-server daemon start"*)
    [ "$state" = connected ] || exit 1
    echo ready > "$LINK" ;;
  *"app-server proxy"*)
    [ "$state" = ready ] || exit 1
    read -r request || exit 1
    echo offline > "$LINK"
    echo "$request" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	master := sshmux.Master{Host: "devbox", Socket: filepath.Join(dir, "master")}
	if err := prepare(ctx, master); err != nil {
		t.Fatal(err)
	}

	addr := &net.UnixAddr{Name: filepath.Join(dir, "client"), Net: "unix"}

	listener, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()

	go serve(ctx, master, listener)

	for _, want := range []string{"first\n", "", "resumed\n"} {
		conn, err := net.DialUnix("unix", nil, addr)
		if err != nil {
			t.Fatal(err)
		}

		deadline, _ := ctx.Deadline()
		_ = conn.SetDeadline(deadline)

		if want != "" {
			if _, err := io.WriteString(conn, want); err != nil {
				t.Fatal(err)
			}
		}

		got, err := io.ReadAll(conn)
		_ = conn.Close()

		if err != nil || string(got) != want {
			t.Fatalf("received %q, %v, want %q", got, err, want)
		}
	}
}
