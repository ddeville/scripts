// Package sshmux manages a private OpenSSH master for a tmux session.
package sshmux

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// CodexRemoteID identifies the per-host master shared by standalone Codex clients.
const CodexRemoteID = "codex-remote"

// Master identifies the connection used by the panes of one local session.
type Master struct {
	Host, ID, Socket string
}

var (
	sshHost = regexp.MustCompile(`^[a-zA-Z0-9_@.%+:/\[\]-]+$`)
	// ErrChannelRefused indicates that the master cannot open another session.
	ErrChannelRefused = errors.New("SSH session refused")
	// ErrSignIn stops automatic retries until the user explicitly runs tm again.
	ErrSignIn = errors.New("SSH requires attention")
)

// ForSession resolves the private control socket without opening a connection.
func ForSession(host, id string) (Master, error) {
	if !sshHost.MatchString(host) || strings.HasPrefix(host, "-") {
		return Master{}, fmt.Errorf("%w: invalid SSH destination %q", os.ErrInvalid, host)
	}

	if id == "" {
		return Master{}, fmt.Errorf("%w: missing SSH connection ID", os.ErrInvalid)
	}

	dir, err := CacheDir()
	if err != nil {
		return Master{}, err
	}

	sum := sha256.Sum256([]byte(host + "\x00" + id))

	return Master{Host: host, ID: id, Socket: filepath.Join(dir, fmt.Sprintf("ssh-%x", sum[:10]))}, nil
}

// running checks only the local control socket.
func (d Master) running(ctx context.Context) bool {
	return exec.CommandContext(ctx, "ssh", "-S", d.Socket, "-O", "check", "--", d.Host).Run() == nil // #nosec G204 -- The validated destination follows --.
}

// Connect starts or reuses the master under the session lock. Let OpenSSH
// select the agent and identities from the caller's environment and config.
func (d Master) Connect(ctx context.Context, agent string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if d.running(ctx) {
		return nil
	}

	cmd := exec.CommandContext(ctx, "ssh", // #nosec G204 -- The validated destination follows --.
		"-S", d.Socket, "-fN", "-oControlMaster=auto", "-oControlPersist=60",
		"-oRemoteCommand=none", "-oConnectTimeout=10", "-oServerAliveInterval=5", "-oServerAliveCountMax=2",
		"-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oClearAllForwardings=yes", "--", d.Host)
	// A ProxyCommand starts before ssh backgrounds itself. Let it outlive tm.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if agent != os.Getenv("SSH_AUTH_SOCK") {
		cmd.Env = append(cmd.Environ(), "SSH_AUTH_SOCK="+agent)
	}

	// A proxy can keep stderr open after ssh backgrounds the master.
	cmd.WaitDelay = time.Second

	var stderr diagnostic

	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			return fmt.Errorf("connect to %s: %w", d.Host, ctx.Err())
		}

		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			if needsSignIn(detail) {
				err = ErrSignIn
			}

			return fmt.Errorf("connect to %s: %w: %s", d.Host, err, detail)
		}

		return fmt.Errorf("connect to %s: %w", d.Host, err)
	}

	return nil
}

// Stop discards a provisional master that did not acquire any panes.
func (d Master) Stop(ctx context.Context) {
	_ = exec.CommandContext(ctx, "ssh", "-S", d.Socket, "-O", "exit", "--", d.Host).Run() // #nosec G204 -- The validated destination follows --.
}

func needsSignIn(message string) bool {
	return strings.Contains(message, "Permission denied") ||
		strings.Contains(message, "Host key verification failed") ||
		strings.Contains(message, "Too many authentication failures")
}

// RunInteractive runs a terminal on the master and returns its SSH exit status.
// A negative status means the command could not run or was canceled.
func (d Master) RunInteractive(ctx context.Context, command string, stdout io.Writer) (int, error) {
	var stderr diagnostic

	cmd := exec.CommandContext(ctx, "ssh", d.channel("-tt", command)...) // #nosec G204 -- Pinned master with a validated destination.
	cmd.SysProcAttr = &syscall.SysProcAttr{Foreground: true}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, io.MultiWriter(os.Stderr, &stderr)
	cmd.WaitDelay = time.Second

	err := cmd.Run()
	if err == nil {
		return 0, nil
	}

	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok || ctx.Err() != nil {
		return -1, fmt.Errorf("run SSH pane: %w", err)
	}

	return max(1, exit.ExitCode()), commandError(err, stderr.String())
}

// channel returns ssh arguments for an existing master only.
// ControlMaster=no alone allows a direct connection if the socket is gone or the master refuses a channel.
func (d Master) channel(tty, command string) []string {
	return []string{
		"-S", d.Socket, "-oControlMaster=no", "-oProxyCommand=false", "-oBatchMode=yes",
		"-oClearAllForwardings=yes", "-oStdinNull=no", "-oRemoteCommand=none", "-oLogLevel=ERROR", "-e", "none", tty, "--", d.Host, command,
	}
}

// commandError distinguishes a rejected session from a broken connection.
func commandError(err error, stderr string) error {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		if exit.ExitCode() == 255 && strings.Contains(stderr, "Session open refused") {
			return fmt.Errorf("%w (check sshd MaxSessions)", ErrChannelRefused)
		}
	}

	if stderr != "" {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr))
	}

	return err
}

// CacheDir locates the user’s session cache.
func CacheDir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate cache directory: %w", err)
	}

	dir := filepath.Join(cache, "tmux-session")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create session cache: %w", err)
	}

	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("inspect SSH socket directory: %w", err)
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%w: SSH socket directory %s must be private", os.ErrPermission, dir)
	}

	return dir, nil
}
