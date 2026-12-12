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

func TestStreamUsesOnlyTheExistingMasterAndReleasesItOnEOF(t *testing.T) {
	dir := t.TempDir()

	const ssh = `#!/bin/sh
case "$*" in
  "-a -S "*"-oProxyCommand=false "*"-T -- devbox proxy") ;;
  *) exit 2 ;;
esac
printf 'ready'
read -r request || exit 1
printf '%s' "$request"
read -r more && exit 1
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)
	master := sshmux.Master{Host: "devbox", Socket: filepath.Join(dir, "master")}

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
	dir := t.TempDir()

	const ssh = `#!/bin/sh
printf 'ready\000'
read -r request || exit 1
case "$*" in
  *truncated) printf 'name=term' ;;
  *blocked) read -r request ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)
	master := sshmux.Master{Host: "devbox", Socket: filepath.Join(dir, "master")}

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

		request, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		reply, err := channel.Next(request)

		stop()

		_ = channel.Close()

		if err == nil || ctx.Err() != nil || (command == "truncated" && !errors.Is(err, io.ErrUnexpectedEOF)) {
			t.Fatalf("%s response = %q, %v (outer timeout %v)", command, reply, err, ctx.Err())
		}
	}
}

func TestSessionControlsWhichMasterPanesUse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)

	socket := func(host, session string) string {
		t.Helper()

		master, err := sshmux.ForSession(host, session)
		if err != nil {
			t.Fatal(err)
		}

		return master.Socket
	}

	first := socket("devbox", "a")
	if first != socket("devbox", "a") || first == socket("devbox", "b") || first == socket("other", "a") {
		t.Fatal("only panes of the same session and host should use the same master")
	}

	if _, err := sshmux.ForSession("devbox", ""); err == nil {
		t.Fatal("a missing session ID must not select a shared master")
	}
}

func TestConnectUsesCurrentAgentAndRefusesUntrustedHost(t *testing.T) {
	dir := t.TempDir()

	const ssh = `#!/bin/sh
case " $* " in *" -O check "*) exit 1 ;; esac
[ "$SSH_AUTH_SOCK" = /new-agent ] || exit 2
case " $* " in *" -oBatchMode=yes "*) ;; *) exit 3 ;; esac
case " $* " in *" -oStrictHostKeyChecking=yes "*) ;; *) exit 4 ;; esac
case " $* " in *" -oClearAllForwardings=yes "*) ;; *) exit 5 ;; esac
echo 'Host key verification failed.' >&2
exit 255
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o700); err != nil { // #nosec G306 -- Executable fixture in a private test directory.
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)
	t.Setenv("SSH_AUTH_SOCK", "/old-agent")

	master := sshmux.Master{Host: "devbox", Socket: filepath.Join(dir, "master")}

	err := master.Connect(t.Context(), "/new-agent")
	if !errors.Is(err, sshmux.ErrSignIn) || !strings.Contains(err.Error(), "Host key verification failed") {
		t.Fatalf("expected an actionable host key failure that stops retries, got %v", err)
	}
}
