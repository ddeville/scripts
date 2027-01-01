package tmux

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// RemoteEnv identifies a remote session and supplies the workspace to new panes.
const RemoteEnv = "TM_REMOTE_WORKSPACE"

// NewRemoteSession sets the command for future windows and splits in the same
// queue that creates the session. Its local working directory is the user's home.
func NewRemoteSession(ctx context.Context, s Session, window, defaultCommand string, command ...string) (string, error) {
	args := []string{
		"new-session", "-d", "-P", "-F", "#{session_id}", "-s", literalFormat(s.Name), "-c", "#{HOME}",
		"-e", literalArg(RemoteEnv + "=" + s.Remote), "-n", literalFormat(window),
	}
	args = appendCommand(args, command)
	args = append(args, ";", "set-option", "-t", "="+s.Name+":", "default-command", literalArg(defaultCommand))

	out, err := run(ctx, args...)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(out), nil
}

// Attachment identifies a local pane and the remote terminal it owns, if any.
type Attachment struct {
	ID, WindowID, SessionID           string
	Host, Connection, Terminal, Agent string
	Dead, NeedsSignIn                 bool
	server                            string
}

// Attachments returns each pane once, even if its window is linked to multiple
// sessions. A pane or window ID limits the lookup to that window.
func Attachments(ctx context.Context, target string) (map[string]Attachment, error) {
	const format = "#{pane_id}\t#{window_id}\t#{pane_dead}\t#{@tm_host}\t#{@tm_connection}\t#{@tm_terminal}\t#{pid}\t#{session_id}\t#{@tm_agent}\t#{@tm_sign_in}"

	args := []string{"-u", "list-panes", "-F", format}
	if target == "" {
		args = append(args, "-a")
	} else {
		args = append(args, "-t", literalArg(target))
	}

	out, err := run(ctx, args...)
	if err != nil {
		if target == "" && (noServer(out) || out == "no current target") {
			return map[string]Attachment{}, nil
		}

		return nil, fmt.Errorf("list pane attachments: %w", err)
	}

	panes := make(map[string]Attachment)

	for line := range strings.Lines(out) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(fields) != 10 {
			return nil, fmt.Errorf("%w: invalid pane record", os.ErrInvalid)
		}

		p := Attachment{
			ID: fields[0], WindowID: fields[1], Dead: fields[2] == "1", Host: fields[3],
			Connection: fields[4], Terminal: fields[5], server: fields[6],
			SessionID: fields[7], NeedsSignIn: fields[9] == "1",
		}
		p.Agent, _ = strconv.Unquote(fields[8])
		panes[p.ID] = p
	}

	return panes, nil
}

// Notify displays a literal message on a local client.
func Notify(ctx context.Context, message string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	_, err := run(ctx, "display-message", "-d", "5000", "-l", literalArg(message))

	return err
}

// Record pins a terminal to this pane, even across moves and respawns.
func (p Attachment) Record(ctx context.Context, project string) error {
	args := []string{
		"set-option", "-p", "-t", p.ID, "@tm_wrapper", strconv.Itoa(os.Getpid()), ";",
		"set-option", "-pu", "-t", p.ID, "@tm_reconnecting", ";",
		"set-option", "-pu", "-t", p.ID, "@tm_sign_in", ";",
		"set-option", "-p", "-t", p.ID, "remain-on-exit", "failed", ";",
		"set-option", "-p", "-t", p.ID, "remain-on-exit-format", "Remote terminal exited or unavailable",
	}

	if project != "" {
		args = append(args, ";", "set-option", "-p", "-t", p.ID, "@tm_host", literalArg(p.Host), ";",
			"set-option", "-p", "-t", p.ID, "@tm_connection", literalArg(p.Connection), ";",
			"set-option", "-p", "-t", p.ID, "@tm_agent", strconv.Quote(p.Agent), ";",
			"set-option", "-p", "-t", p.ID, "@tm_project", literalArg(project), ";",
			"set-option", "-p", "-t", p.ID, "@tm_terminal", literalArg(p.Terminal))
	}

	_, err := run(ctx, args...)

	return err
}

// BeginReconnect marks the pane unavailable and reads the current agent.
func (p Attachment) BeginReconnect(ctx context.Context) (string, error) {
	return p.readAgent(ctx, "set-option", "-p", "-t", p.ID, "@tm_reconnecting", "1", ";")
}

// CurrentAgent picks up changes made by an explicit open since startup.
func (p Attachment) CurrentAgent(ctx context.Context) (string, error) {
	return p.readAgent(ctx)
}

func (p Attachment) readAgent(ctx context.Context, args ...string) (string, error) {
	out, err := run(ctx, append(args, "display-message", "-p", "-t", p.ID, "#{@tm_agent}")...)
	if err != nil {
		return "", err
	}

	agent, err := strconv.Unquote(strings.TrimSpace(out))
	if err != nil {
		return "", fmt.Errorf("read pane agent: %w", err)
	}

	return agent, nil
}

// EndReconnect makes the pane visible to agent discovery again.
func (p Attachment) EndReconnect(ctx context.Context) error {
	_, err := run(ctx, "set-option", "-pu", "-t", p.ID, "@tm_reconnecting")
	return err
}

// SetRemote updates the workspace inherited by future windows and splits.
func SetRemote(ctx context.Context, session, metadata string) error {
	_, err := run(ctx, "set-environment", "-t", session, RemoteEnv, literalArg(metadata))
	return err
}

// SetAgent keeps the login context with the pane even after it moves.
func (p Attachment) SetAgent(ctx context.Context, agent string) error {
	return p.change(ctx, commandLine("set-option", "-p", "-t", p.ID, "@tm_agent", strconv.Quote(agent)))
}

// MarkEnded preserves scrollback and removes the reconnect notice after a
// complete inventory confirms the program ended while disconnected.
func (p Attachment) MarkEnded(ctx context.Context) error {
	if p.Dead {
		return p.change(ctx, "set-option -pu -t "+p.ID+" @tm_sign_in ; set-option -p -t "+p.ID+" remain-on-exit-format 'Remote terminal ended'")
	}

	// The live wrapper follows its pane across window moves.
	_, err := run(ctx, "set-option", "-pu", "-t", p.ID, "@tm_reconnecting", ";",
		"set-option", "-p", "-t", p.ID, "remain-on-exit-format", "Remote terminal ended")

	return err
}

// RequireSignIn leaves a notice in the status line until the next attachment.
func (p Attachment) RequireSignIn(ctx context.Context) error {
	_, err := run(ctx, "set-option", "-p", "-t", p.ID, "@tm_sign_in", "1")

	return err
}

// CloseOnExit discards a rejected split even if tmux normally retains exits.
func (p Attachment) CloseOnExit(ctx context.Context) error {
	return p.change(ctx, "set-option -p -t "+p.ID+" remain-on-exit off")
}

// Resume replaces a dead client or a wrapper parked after a failed login.
func (p Attachment) Resume(ctx context.Context, command ...string) error {
	flags := "-t"
	if p.NeedsSignIn {
		flags = "-k -t"
	}

	return p.change(ctx, "respawn-pane "+flags+" "+p.ID+" "+commandLine(command...))
}

// KillPane removes this pane from its local window.
func (p Attachment) KillPane(ctx context.Context) error {
	return p.change(ctx, "kill-pane -t "+p.ID)
}

// An explicit open may replace a failed wrapper only while it is still
// waiting for login. A moved or newly started pane must be left alone.
func (p Attachment) change(ctx context.Context, command string) error {
	same := "#{==:#{pid}/#{window_id}/#{@tm_terminal}," + p.server + "/" + p.WindowID + "/" + p.Terminal + "}"
	if p.Dead {
		same = "#{&&:#{pane_dead}," + same + "}"
	} else if p.NeedsSignIn {
		same = "#{&&:#{&&:#{@tm_sign_in},#{==:#{pane_pid},#{@tm_wrapper}}}," + same + "}"
	}

	out, err := run(ctx, "if-shell", "-F", "-t", p.ID, same, command, "display-message -p changed")
	if err != nil {
		return err
	}

	if out != "" {
		return fmt.Errorf("%w: pane %s changed", os.ErrInvalid, p.ID)
	}

	return nil
}
