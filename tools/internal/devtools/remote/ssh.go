// Package remote runs the Linux installer over one private SSH channel.
package remote

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/arch"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/sshmux"
)

const bootstrap = `set -eu
umask 077
uname -s -m
IFS= read -r size || exit 0
dir=$(mktemp -d "$HOME/.devbox-bootstrap.XXXXXXXX")
trap 'rm -f "$dir/helper" "$dir/artifact"; rmdir "$dir"' EXIT
head -c "$size" > "$dir/helper"
test "$(wc -c < "$dir/helper")" -eq "$size"
chmod 700 "$dir/helper"
cd "$dir"
./helper
`

// Run builds a small helper for the target CPU on the machine with the checkout.
func Run(ctx context.Context, home, host string, use func(*Client, []devtools.Tool) error) error {
	master, err := sshmux.ForSession(host, "devbox-"+rand.Text())
	if err != nil {
		return fmt.Errorf("prepare SSH: %w", err)
	}

	if err := master.Connect(ctx, os.Getenv("SSH_AUTH_SOCK")); err != nil {
		return fmt.Errorf("start SSH: %w", err)
	}

	defer func() {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		master.Stop(stop)
	}()

	command := "exec " + shell.Join("sh", "-c", bootstrap)

	err = master.RunStream(ctx, command, func(conn net.Conn) error {
		in := bufio.NewReaderSize(conn, 64<<10)

		line, err := in.ReadSlice('\n')
		if err != nil {
			return fmt.Errorf("read remote platform: %w", err)
		}

		cpu, ok := strings.CutPrefix(strings.TrimSpace(string(line)), "Linux ")
		if !ok {
			return fmt.Errorf("%w: expected a Linux host, got %q", os.ErrInvalid, line)
		}

		a, err := arch.Parse(cpu)
		if err != nil {
			return fmt.Errorf("remote platform: %w", err)
		}

		tools, err := devtools.Catalog(a.Go)
		if err != nil {
			return fmt.Errorf("load remote catalog: %w", err)
		}

		if err := sendHelper(ctx, home, a.Go, conn); err != nil {
			return err
		}

		return use(&Client{in: in, out: conn}, tools)
	})
	if err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}

	return nil
}

func sendHelper(ctx context.Context, home, goarch string, dst io.Writer) error {
	dir, err := os.MkdirTemp("", "devbox-bootstrap-*")
	if err != nil {
		return fmt.Errorf("create build directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	path := filepath.Join(dir, "helper")
	cmd := exec.CommandContext(ctx, "go", "build", // #nosec G204 -- Fixed package and private build directory.
		"-trimpath",
		"-buildvcs=false",
		"-ldflags=-s -w",
		"-o", path,
		"./internal/devtools/remote/helper",
	)
	cmd.Dir = filepath.Join(home, "scripts", "tools")
	cmd.Env = append(cmd.Environ(), "GOOS=linux", "GOARCH="+goarch, "CGO_ENABLED=0", "GOPROXY=off")
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build remote installer in %s: %w", cmd.Dir, err)
	}

	data, err := os.ReadFile(path) // #nosec G304 -- Built in our private directory.
	if err != nil {
		return fmt.Errorf("read remote installer: %w", err)
	}

	if _, err := fmt.Fprintf(dst, "%d\n", len(data)); err != nil {
		return fmt.Errorf("send installer size: %w", err)
	}

	if _, err := dst.Write(data); err != nil {
		return fmt.Errorf("send installer: %w", err)
	}

	return nil
}
