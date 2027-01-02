package sshmux

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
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

// HasSpareSession tests admission on the existing master while the caller
// holds the management lock. Only sshd knows its effective MaxSessions.
func (d Master) HasSpareSession(ctx context.Context) bool {
	return d.managementCommand(ctx, "true").Run() == nil
}

// Output runs a short management command on the existing master with optional input.
func (d Master) Output(ctx context.Context, command string, input io.Reader) ([]byte, error) {
	var stderr diagnostic

	cmd := d.managementCommand(ctx, command)
	cmd.Stdin, cmd.Stderr = input, &stderr

	out, err := cmd.Output()
	if err != nil {
		return nil, commandError(err, stderr.String())
	}

	return out, nil
}

// Run executes a non-interactive command on the master. When socket is non-nil,
// SSH uses it directly for stdin and stdout without copying data through Go.
func (d Master) Run(ctx context.Context, command string, socket *os.File) error {
	var stderr diagnostic

	cmd := d.managementCommand(ctx, command)
	cmd.Stderr = &stderr

	if socket != nil {
		cmd.Stdin, cmd.Stdout = socket, socket
	}

	if err := cmd.Run(); err != nil {
		return commandError(err, stderr.String())
	}

	return nil
}

// RunStream connects a protocol client to a non-interactive command on the
// existing master. Wait for ssh to release its slot before returning.
func (d Master) RunStream(ctx context.Context, command string, use func(net.Conn) error) error {
	client, peer := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = peer.Close() }()

	var stderr diagnostic

	cmd := d.managementCommand(ctx, command)
	cmd.Stdout, cmd.Stderr = peer, &stderr
	// Deliver EOF to the proxy before resorting to WaitDelay's kill. The
	// master may still own its channel after the local ssh process exits.
	cmd.Cancel = client.Close

	// Copy stdin separately so an early SSH exit can close the client even
	// while the client is waiting for its first response.
	in, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open SSH stdin: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start SSH stream: %w", err)
	}

	go func() {
		_, _ = io.Copy(in, peer)
		_ = in.Close()
	}()

	done := make(chan error, 1)

	go func() {
		done <- cmd.Wait()

		_ = peer.Close()
	}()

	err = use(client)
	_ = client.Close()

	if waitErr := <-done; waitErr != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("run SSH stream: %w", ctx.Err())
		}

		return fmt.Errorf("run SSH stream: %w", commandError(waitErr, stderr.String()))
	}

	return err
}

func (d Master) managementCommand(ctx context.Context, command string) *exec.Cmd {
	args := append([]string{"-a"}, d.channel("-T", command)...)
	cmd := exec.CommandContext(ctx, "ssh", args...) // #nosec G204 -- Destination follows -- and the control socket is private.
	cmd.WaitDelay = time.Second

	return cmd
}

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

	cmd := d.managementCommand(ctx, command)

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
