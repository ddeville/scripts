// Package tmux manages sessions, windows, panes, and clients.
package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

var (
	errClientCount   = errors.New("expected exactly one attached tmux client")
	errServerChanged = errors.New("tmux server changed")
)

// SingleClient returns the only attached client, refusing an ambiguous choice.
func SingleClient(ctx context.Context) (string, error) {
	output, err := run(ctx, "list-clients", "-F", "#{client_name}")
	if err != nil {
		return "", fmt.Errorf("read tmux clients: %w", err)
	}

	clients := strings.Fields(output)
	if len(clients) != 1 {
		return "", fmt.Errorf("%w (found %d)", errClientCount, len(clients))
	}

	return clients[0], nil
}

// Pane describes a local pane and its managed remote terminal, if any.
type Pane struct {
	ID              string
	SessionNumber   int
	Command         string
	Title           string
	Dead            bool
	Host            string
	Connection      string
	Terminal        string
	CodexRemoteHost string
}

const codexRemoteHost = "@codex_remote_host"

// TrackRemoteCodex advertises a standalone client without making its pane a
// managed workspace terminal. Status discovery is optional, even inside tmux.
func TrackRemoteCodex(ctx context.Context, host string) func() {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" || os.Getenv("TMUX") == "" {
		return func() {}
	}

	update := func(flags string, values ...string) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()

		args := []string{"-N", "set-option", flags, "-t", pane, codexRemoteHost}
		_, err := run(ctx, append(args, values...)...)

		return err
	}

	if err := update("-p", literalArg(host)); err != nil {
		return func() {}
	}

	return func() { _ = update("-pu") }
}

const serverFormat = "#{pid}\t#{socket_path}"

// ServerID identifies this server even if tmux reuses its socket path later.
func ServerID(ctx context.Context) (string, error) {
	id, err := run(ctx, "-N", "display-message", "-p", serverFormat)
	if err != nil {
		return "", fmt.Errorf("identify tmux server: %w", err)
	}

	return strings.TrimSuffix(id, "\n"), nil
}

// ListPanes lists panes across all sessions in the current server.
func ListPanes(ctx context.Context) ([]Pane, error) {
	return ListServerPanes(ctx, "")
}

// ListServerPanes also checks that a long-lived caller still has its server.
func ListServerPanes(ctx context.Context, server string) ([]Pane, error) {
	const format = "#{pane_id}\t#{session_id}\t#{pane_dead}\t#{@tm_host}\t#{@tm_connection}\t#{@tm_terminal}\t#{" + codexRemoteHost + "}\t#{pane_current_command}\t#{pane_title}"

	output, err := run(ctx, "-N", "-u", "display-message", "-p", serverFormat, ";", "list-panes", "-a", "-F", format)
	if err != nil {
		return nil, fmt.Errorf("read tmux panes: %w", err)
	}

	id, output, ok := strings.Cut(output, "\n")
	if !ok || server != "" && id != server {
		return nil, errServerChanged
	}

	var panes []Pane

	for line := range strings.Lines(output) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 9)
		if len(fields) != 9 {
			continue
		}

		sessionNumber, err := strconv.Atoi(strings.TrimPrefix(fields[1], "$"))
		if err != nil {
			continue
		}

		panes = append(panes, Pane{
			ID: fields[0], SessionNumber: sessionNumber, Dead: fields[2] == "1",
			Host: fields[3], Connection: fields[4], Terminal: fields[5],
			CodexRemoteHost: fields[6], Command: fields[7], Title: fields[8],
		})
	}

	return panes, nil
}

// SwitchPane selects a pane for the given client, or the current client if empty.
func SwitchPane(ctx context.Context, pane, client string) error {
	return switchClient(ctx, pane, client)
}
