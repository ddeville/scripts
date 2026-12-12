package sshmux

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// diagnostic retains only a bounded prefix of SSH stderr, even for long-lived panes.
type diagnostic struct{ text strings.Builder }

func (d *diagnostic) Write(b []byte) (int, error) {
	const limit = 16 << 10
	d.text.Write(b[:min(len(b), limit-d.text.Len())])

	return len(b), nil
}

func (d *diagnostic) String() string { return d.text.String() }

// Control holds one non-interactive SSH channel until Close. The remote command
// sends NUL-terminated fields and exits on EOF from the caller.
type Control struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Scanner
	stderr diagnostic
	cancel context.CancelFunc
}

// OpenControl starts a management command without forwarding the agent.
func (d Master) OpenControl(ctx context.Context, command string) (*Control, error) {
	ctx, cancel := context.WithCancel(ctx)

	args := append([]string{"-a"}, d.channel("-T", command)...)
	cmd := exec.CommandContext(ctx, "ssh", args...) // #nosec G204 -- Destination follows -- and the control socket is private.
	cmd.WaitDelay = time.Second

	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("open management stdin: %w", err)
	}

	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()

		_ = in.Close()

		return nil, fmt.Errorf("open management stdout: %w", err)
	}

	c := &Control{cmd: cmd, in: in, out: bufio.NewScanner(out), cancel: cancel}
	c.out.Buffer(nil, 4<<20)
	c.out.Split(func(data []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, 0); i >= 0 {
			return i + 1, data[:i], nil
		}

		if eof && len(data) != 0 {
			return 0, nil, io.ErrUnexpectedEOF
		}

		return 0, nil, nil
	})

	cmd.Stderr = &c.stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start management session: %w", err)
	}
	// Even after the local ssh process dies, the master may own the pipe.
	context.AfterFunc(ctx, func() { _ = out.Close() })

	return c, nil
}

// Read returns one complete response field.
func (c *Control) Read() (string, error) {
	if c.out.Scan() {
		return c.out.Text(), nil
	}

	if err := c.out.Err(); err != nil {
		c.cancel() // Don't wait on a writer blocked by an oversized response.
		return "", fmt.Errorf("read management reply: %w", err)
	}

	if err := c.Close(); err != nil {
		return "", err
	}

	return "", fmt.Errorf("read management reply: %w", io.ErrUnexpectedEOF)
}

// Next requests another response. A timeout invalidates the channel.
func (c *Control) Next(ctx context.Context) (string, error) {
	stop := context.AfterFunc(ctx, c.cancel)
	defer stop()

	if _, err := io.WriteString(c.in, "\n"); err != nil {
		return "", fmt.Errorf("request management reply: %w", err)
	}

	return c.Read()
}

// Close ends the management session and waits for SSH to release its slot.
func (c *Control) Close() error {
	if c.cmd == nil {
		return nil
	}
	defer c.cancel()

	_ = c.in.Close()
	err := c.cmd.Wait()

	c.cmd = nil
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return commandError(err, c.stderr.String())
	}

	return nil
}
