package remote

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/ddeville/scripts/tools/internal/session/bridge"
	"github.com/ddeville/scripts/tools/internal/shell"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

// Each pane takes a copy of the management channel's setup and supplies its
// own ready callback. The staging directory is only valid until that call.
type paneStartup struct {
	bridgeDir string
	ready     func()
}

// Stage forwards on the existing management channel. sshd leaves socket files
// behind on cancellation, even if MaxSessions refused the pane before its
// startup command ran. Reclaim any sockets the panes didn't take.
func (m *management) openWithBridge(ctx context.Context, agent, command string) error {
	const setup = `dir="$HOME/.cache/tm-bridge"
if mkdir -p -m 700 "$dir" && chmod 700 "$dir" && stage=$(mktemp -d "$dir/.XXXXXXXX"); then
    trap 'rm -f -- "$stage"/bridge-*; rmdir "$stage"' EXIT
    printf '%s' "$stage"
fi
printf '\000'
`

	if err := m.open(ctx, agent, shell.RemoteScript(setup+"("+command+")")); err != nil {
		return err
	}

	dir, err := m.channel.Read()
	if err != nil {
		return fmt.Errorf("read bridge directory: %w", err)
	}

	m.startup.bridgeDir = dir

	return nil
}

func (s *paneStartup) send(w io.Writer) error {
	if _, err := io.WriteString(w, s.bridgeDir+"\x00"); err != nil {
		return fmt.Errorf("send bridge directory: %w", err)
	}

	return nil
}

func (s *paneStartup) receive(r io.Reader) error {
	dir, err := bufio.NewReader(r).ReadSlice(0)
	if err != nil {
		return fmt.Errorf("read bridge directory: %w", err)
	}

	s.bridgeDir = string(dir[:len(dir)-1])

	return nil
}

// Each attachment gets a fresh forward. The shell inside zmx outlives both
// the SSH master and the wrapper, so it needs a stable per-terminal name.
func (s *paneStartup) forwardBridge(ctx context.Context, p pane, command string) (string, func()) {
	plain := func() (string, func()) { return command, func() {} }
	if s.bridgeDir == "" {
		return plain()
	}

	name := "bridge-" + rand.Text()[:16]
	local := filepath.Join(filepath.Dir(p.master.Socket), name)
	remote := path.Join(s.bridgeDir, name)

	server, err := bridge.Listen(ctx, local, paneBridge{source: p.target})
	if err != nil {
		return plain()
	}

	cancel, err := p.master.ForwardSocket(ctx, remote, local)
	if err != nil {
		_ = server.Close()
		return plain()
	}

	// Rename atomically before zmx signals readiness. An old SSH session may
	// finish after its replacement, so only unlink the socket we installed.
	const setup = `if mv -f -- "$1" "$2"; then
    export ` + bridge.SocketEnv + `="$2"
    socket=$(ls -di "$2")
    trap 'if [ "$(ls -di "$2" 2>/dev/null)" = "$socket" ]; then rm -f -- "$2"; fi' EXIT
    trap 'exit 1' HUP
fi
`

	stable := path.Join(path.Dir(s.bridgeDir), p.target.Terminal)

	return shell.RemoteScript(setup+"("+command+")", remote, stable), func() {
		_ = server.Close()

		cancel()
	}
}

// The wrapper owns the SSH destination and the choice of tmux client.
type paneBridge struct{ source tmux.Attachment }

func (paneBridge) Ping(context.Context, *bridge.PingRequest) (*bridge.PingResponse, error) {
	return &bridge.PingResponse{}, nil
}

func (b paneBridge) LookupWorkspace(ctx context.Context, req *bridge.LookupWorkspaceRequest) (*bridge.LookupWorkspaceResponse, error) {
	prefixes, err := TerminalPrefixes(ctx, b.source.Host, req.GetPath())
	if err != nil {
		return nil, err
	}

	return &bridge.LookupWorkspaceResponse{TerminalPrefixes: prefixes}, nil
}

// TerminalPrefixes finds the default and named workspaces for a remote checkout.
func TerminalPrefixes(ctx context.Context, host, dir string) ([]string, error) {
	if !path.IsAbs(dir) {
		return nil, fmt.Errorf("%w: expected an absolute workspace path", os.ErrInvalid)
	}

	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list workspace sessions: %w", err)
	}

	// The default workspace's terminals can outlive its tmux session.
	base := Workspace{Host: host, Path: dir, Name: path.Base(dir)}
	prefixes := []string{base.prefix()}

	for _, session := range sessions {
		w := ParseWorkspace(session.Remote)
		if w.Host == base.Host && w.Path == dir && w.Name != base.Name {
			prefixes = append(prefixes, w.prefix())
		}
	}

	return prefixes, nil
}

func (b paneBridge) OpenWorkspace(ctx context.Context, req *bridge.OpenWorkspaceRequest) (*bridge.OpenWorkspaceResponse, error) {
	if !path.IsAbs(req.GetPath()) {
		return nil, fmt.Errorf("%w: expected an absolute workspace path", os.ErrInvalid)
	}

	agent, err := b.source.CurrentAgent(ctx)
	if err != nil {
		return nil, fmt.Errorf("read workspace agent: %w", err)
	}

	r := openRequest{path: req.GetPath(), agent: agent}
	if req.ForkThreadId != nil {
		r.options.Fork = &ForkOptions{Thread: req.GetForkThreadId()}
	} else {
		r.options.Resume = true
	}

	target, _, err := r.onHost(ctx, b.source.Host)
	if err != nil {
		return nil, err
	}

	if req.GetSwitchClient() {
		client, err := b.source.ActiveClient(ctx)
		if err != nil {
			return nil, fmt.Errorf("opened %s but could not select a client for the source pane: %w", target.Name, err)
		}

		if err := tmux.SwitchSession(ctx, target.ID, client); err != nil {
			return nil, fmt.Errorf("opened %s but could not switch to it: %w", target.Name, err)
		}
	}

	return &bridge.OpenWorkspaceResponse{SessionId: target.ID}, nil
}
