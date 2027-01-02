// Package remote manages SSH-backed workspaces in the local tmux server.
package remote

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ddeville/scripts/tools/internal/session"
	"github.com/ddeville/scripts/tools/internal/session/lock"
	"github.com/ddeville/scripts/tools/internal/sshmux"
	"github.com/ddeville/scripts/tools/internal/tmux"
	"github.com/ddeville/scripts/tools/internal/tui"
)

// tmux expands session names as formats, even when passed as separate arguments.
func displayName(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("@/_- ", r) {
			return r
		}

		return '_'
	}, s)
}

// ParseWorkspace reads the stable identity in a session's TM_REMOTE_WORKSPACE.
// Local sessions have an empty identity.
func ParseWorkspace(value string) Workspace {
	return parseSession(value).Workspace
}

func parseSession(value string) remoteSession {
	var s remoteSession
	if value == "" || json.Unmarshal([]byte(value), &s) != nil || s.Connection == "" {
		return remoteSession{}
	}

	return s
}

// Index by canonical path. A previous request is a hint for choosing a
// connection, but the freshly resolved directory determines ownership.
func matchingSessions(sessions []tmux.Session, host, request, name string) (map[string]remoteSession, remoteSession) {
	known := make(map[string]remoteSession)

	var candidate remoteSession

	for _, target := range sessions {
		s := parseSession(target.Remote)
		if s.Host != host || s.Name != cmp.Or(name, path.Base(s.Path)) {
			continue
		}

		s.target = target
		known[s.Path] = s

		if s.Request == request {
			candidate = s
		}
	}

	if exact, ok := known[request]; ok {
		candidate = exact
	}

	return known, candidate
}

// Options names the workspace and selects how to start its initial windows.
type Options struct {
	Name   string
	Bare   bool
	Fork   *ForkOptions
	Resume bool
}

// ForkOptions starts the initial Codex window from a thread on the host.
// An empty Thread opens the conversation picker.
type ForkOptions struct {
	Thread string
	// Codex 0.180 rejects saved permissions across directories. By default
	// use --approve-for-me, matching the shared workspace-write preset.
	UseSavedPermissions bool
}

func (o Options) initialProgram(role, dir string) []string {
	switch role {
	case "editor":
		return []string{"sh", "-c", `exec ${EDITOR:-nvim}`}
	case "codex":
		if o.Fork != nil {
			return session.CodexFork(dir, o.Fork.Thread, !o.Fork.UseSavedPermissions)
		}

		if o.Resume {
			return []string{"codex", "resume"}
		}

		return []string{"codex"}
	default:
		return nil
	}
}

// A pane wrapper can outlive its login. Keep the current agent with the
// request so new connections and restored panes use the same credentials.
type openRequest struct {
	path    string
	agent   string
	options Options
}

// Open finds or creates a workspace and reconciles its remote terminals.
func Open(ctx context.Context, host, request string, options Options) (tmux.Session, bool, error) {
	r := openRequest{path: request, agent: os.Getenv("SSH_AUTH_SOCK"), options: options}
	return r.onHost(ctx, host)
}

// OpenWithMaster takes ownership of a private master. A new session keeps it
// even if a later setup step fails. An existing session keeps its own master.
func OpenWithMaster(ctx context.Context, master sshmux.Master, request string, options Options) (tmux.Session, bool, error) {
	r := openRequest{path: request, agent: os.Getenv("SSH_AUTH_SOCK"), options: options}
	return r.withMaster(ctx, master)
}

func (r openRequest) onHost(ctx context.Context, host string) (tmux.Session, bool, error) {
	master, err := sshmux.ForSession(host, rand.Text())
	if err != nil {
		return tmux.Session{}, false, fmt.Errorf("prepare workspace connection: %w", err)
	}

	return r.withMaster(ctx, master)
}

func (r openRequest) withMaster(ctx context.Context, master sshmux.Master) (tmux.Session, bool, error) {
	target, created, err := r.open(ctx, master)
	if !created {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		master.Stop(stop)
	}

	return target, created, err
}

func (r openRequest) open(ctx context.Context, initial sshmux.Master) (tmux.Session, bool, error) {
	host, request := initial.Host, r.path
	if host == "" || request == "" {
		return tmux.Session{}, false, fmt.Errorf("%w: expected an SSH host and remote path", os.ErrInvalid)
	}

	helper, err := exec.LookPath("tmux-remote-pane")
	if err != nil {
		return tmux.Session{}, false, fmt.Errorf("locate tmux-remote-pane: %w", err)
	}

	if request == "~" {
		request = "."
	}

	if !path.IsAbs(request) {
		request = "./" + strings.TrimPrefix(strings.TrimPrefix(request, "~/"), "./")
	}

	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()

	// Concurrent opens may resolve to the same workspace via different symlinks.
	lookup, err := lock.Host(ctx, host)
	if err != nil {
		return tmux.Session{}, false, fmt.Errorf("lock workspace lookup: %w", err)
	}
	defer func() { _ = lookup.Close() }()

	sessions, err := tmux.ListSessions(ctx)
	if err != nil {
		return tmux.Session{}, false, fmt.Errorf("list sessions: %w", err)
	}

	known, candidate := matchingSessions(sessions, host, request, r.options.Name)

	for range 2 {
		master := initial
		if candidate.Connection != "" {
			master, err = sshmux.ForSession(host, candidate.Connection)
			if err != nil {
				return tmux.Session{}, false, fmt.Errorf("find session connection: %w", err)
			}
		}

		m, err := acquire(ctx, master)
		if err != nil {
			return tmux.Session{}, false, err
		}

		if err := m.inspect(ctx, r.agent, request); err != nil {
			m.close()
			return tmux.Session{}, false, fmt.Errorf("inspect workspace: %w", err)
		}

		owner := known[m.dir]
		if owner.target.ID == candidate.target.ID {
			owner.Request, owner.Agent = request, r.agent
			err := owner.reconcile(ctx, m, r.options, helper)
			created := candidate.target.ID == "" && owner.target.ID != ""

			return owner.target, created, err
		}

		m.close()

		candidate = owner
	}

	return tmux.Session{}, false, fmt.Errorf("%w: remote workspace changed while opening %s", os.ErrInvalid, request)
}

func (s *remoteSession) reconcile(ctx context.Context, m *management, options Options, helper string) error {
	defer m.close()

	if !path.IsAbs(m.dir) || !utf8.ValidString(m.dir) {
		return fmt.Errorf("%w: invalid remote directory", os.ErrInvalid)
	}

	if s.target.ID == "" {
		s.Workspace = Workspace{Host: m.master.Host, Path: m.dir, Name: cmp.Or(options.Name, path.Base(m.dir))}
		s.Connection = m.master.ID
		s.target.Name = "r/" + displayName(s.Name)
	}

	s.target.Path = s.Path

	meta, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode workspace: %w", err)
	}

	if s.target.ID != "" && s.target.Remote != string(meta) {
		if err := tmux.SetRemote(ctx, s.target.ID, string(meta)); err != nil {
			return fmt.Errorf("update workspace: %w", err)
		}
	}

	s.target.Remote = string(meta)

	panes, err := tmux.Attachments(ctx, "")
	if err != nil {
		return fmt.Errorf("find existing remote panes: %w", err)
	}

	plan, err := s.plan(panes, m.inventory, options.Bare)
	if err != nil {
		return err
	}

	prefix := s.prefix()
	for _, p := range panes {
		if p.Host == s.Host && strings.HasPrefix(p.Terminal, prefix) && p.Agent != s.Agent {
			if err := p.SetAgent(ctx, s.Agent); err != nil {
				return fmt.Errorf("update agent for %s: %w", p.ID, err)
			}
		}
	}

	// A moved pane can outlive its original session. Reattach it under its
	// original master without holding two management locks at once.
	primary := make([]window, 0, len(plan.start))
	moved := make(map[string][]window)

	for _, w := range plan.start {
		if w.terminal == "" {
			w.program = options.initialProgram(w.role, s.Path)
		}

		if id := w.pane.Connection; id != "" && id != s.Connection {
			moved[id] = append(moved[id], w)
		} else {
			primary = append(primary, w)
		}
	}

	started, startErr := m.startPanes(ctx, &s.target, primary, helper)
	m.close()

	for connection, windows := range moved {
		startErr = errors.Join(startErr, s.resumeMoved(ctx, connection, windows, helper))
	}

	if len(plan.deferred) > 0 {
		startErr = errors.Join(startErr, fmt.Errorf("%w: zmx terminals unreachable: %s", os.ErrDeadlineExceeded, strings.Join(plan.deferred, ", ")))
	}

	if startErr != nil {
		if !plan.live && !started {
			return startErr
		}

		message := "tm: " + tui.CleanLine(startErr.Error())
		_, _ = fmt.Fprintln(os.Stderr, message)
		_ = tmux.Notify(ctx, message)
	}

	// A wrapper waiting for login can exit once the terminal is known gone.
	// Retain the old layout if rebuilding the whole session failed.
	for _, p := range plan.ended {
		if plan.rebuild && !started {
			continue
		}

		if p.NeedsSignIn || plan.rebuild && p.SessionID == s.target.ID {
			if err := p.KillPane(ctx); err != nil {
				return fmt.Errorf("retire ended pane: %w", err)
			}
		} else {
			_ = p.MarkEnded(ctx)
		}
	}

	if plan.rebuild && !options.Bare && options.Fork != nil && startErr == nil {
		if err := tmux.SelectWindow(ctx, s.target.ID, "codex"); err != nil {
			return fmt.Errorf("select Codex window: %w", err)
		}
	}

	return nil
}

func (s *remoteSession) resumeMoved(ctx context.Context, connection string, windows []window, helper string) error {
	master, err := sshmux.ForSession(s.Host, connection)
	if err != nil {
		return fmt.Errorf("find original connection: %w", err)
	}

	m, err := acquire(ctx, master)
	if err != nil {
		return err
	}
	defer m.close()

	if err := m.inspect(ctx, s.Agent, ""); err != nil {
		return err
	}

	_, err = m.startPanes(ctx, nil, windows, helper)

	return err
}
