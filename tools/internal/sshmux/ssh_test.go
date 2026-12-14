//nolint:paralleltest // Each fixture puts its own ssh command on PATH.
package sshmux_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
)

func fakeMaster(t *testing.T, script string) sshmux.Master {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+script), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)

	return sshmux.Master{Host: "devbox", Socket: filepath.Join(dir, "master")}
}

func TestStreamUsesOnlyTheExistingMasterAndReleasesItOnEOF(t *testing.T) {
	master := fakeMaster(t, `
case "$*" in
  "-a -S $EXPECTED_SOCKET "*"-oProxyCommand=false "*"-T -- devbox proxy") ;;
  *) exit 2 ;;
esac
printf 'ready'
read -r request || exit 1
printf '%s' "$request"
read -r more && exit 1
exit 0
`)
	t.Setenv("EXPECTED_SOCKET", master.Socket)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	err := master.RunStream(ctx, "proxy", func(conn net.Conn) error {
		buffer := make([]byte, 5)
		if _, err := io.ReadFull(conn, buffer); err != nil || string(buffer) != "ready" {
			t.Fatalf("stream greeting %q: %v", buffer, err)
		}

		if _, err := io.WriteString(conn, "hello\n"); err != nil {
			t.Fatal(err)
		}

		if _, err := io.ReadFull(conn, buffer); err != nil || string(buffer) != "hello" {
			t.Fatalf("stream reply %q: %v", buffer, err)
		}

		return nil
	})
	if err != nil || ctx.Err() != nil {
		t.Fatalf("stream did not close cleanly: %v (timeout %v)", err, ctx.Err())
	}

	// Moving the picker selection cancels a pending activity read. Closing
	// the stream must unblock both the reader and the remote command.
	request, stop := context.WithCancel(ctx)
	defer stop()

	err = master.RunStream(request, "proxy", func(conn net.Conn) error {
		if _, err := io.CopyN(io.Discard, conn, 5); err != nil {
			t.Fatal(err)
		}

		stop()

		_, _ = io.Copy(io.Discard, conn)

		return nil
	})
	if !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Fatalf("stream cancellation = %v (timeout %v)", err, ctx.Err())
	}
}

func TestControlRejectsIncompleteRepliesAndCancelsBlockedReads(t *testing.T) {
	master := fakeMaster(t, `
printf 'ready\000'
read -r request || exit 1
printf 'complete\000'
read -r request || exit 1
printf 'partial'
case "$*" in *blocked) read -r request ;; esac
`)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	for _, command := range []string{"truncated", "blocked"} {
		channel, err := master.OpenControl(ctx, command)
		if err != nil {
			t.Fatal(err)
		}

		if first, err := channel.Read(); err != nil || first != "ready" {
			t.Fatalf("initial response = %q, %v", first, err)
		}

		if next, err := channel.Next(ctx); err != nil || next != "complete" {
			t.Fatalf("complete response = %q, %v", next, err)
		}

		request, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		reply, err := channel.Next(request)
		expired := errors.Is(request.Err(), context.DeadlineExceeded)

		stop()

		_ = channel.Close()

		if err == nil || reply != "" || ctx.Err() != nil {
			t.Fatalf("%s response = %q, %v (outer timeout %v)", command, reply, err, ctx.Err())
		}

		if command == "truncated" && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("expected a truncated reply, got %v", err)
		}

		if command == "blocked" && !expired {
			t.Fatalf("blocked read failed before cancellation: %v", err)
		}
	}
}

func TestConnectUsesCurrentAgentAndRefusesUntrustedHost(t *testing.T) {
	master := fakeMaster(t, `
case " $* " in *" -O check "*) exit 1 ;; esac
[ "$SSH_AUTH_SOCK" = /new-agent ] || exit 2
case " $* " in *" -oBatchMode=yes "*) ;; *) exit 3 ;; esac
case " $* " in *" -oStrictHostKeyChecking=yes "*) ;; *) exit 4 ;; esac
case " $* " in *" -oClearAllForwardings=yes "*) ;; *) exit 5 ;; esac
echo 'Host key verification failed.' >&2
exit 255
`)
	t.Setenv("SSH_AUTH_SOCK", "/old-agent")

	err := master.Connect(t.Context(), "/new-agent")
	if !errors.Is(err, sshmux.ErrSignIn) || !strings.Contains(err.Error(), "Host key verification failed") {
		t.Fatalf("expected an actionable host key failure that stops retries, got %v", err)
	}
}
