package sshmux_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ddeville/scripts/tools/internal/sshmux"
)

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
