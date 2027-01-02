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
	return singleClient(ctx, "1")
}

// ActiveClient selects the client viewing this pane, even if the pane moved.
func (p Attachment) ActiveClient(ctx context.Context) (string, error) {
	return singleClient(ctx, "#{==:#{pane_id},"+p.ID+"}")
}

func singleClient(ctx context.Context, filter string) (string, error) {
	output, err := run(ctx, "list-clients", "-f", filter, "-F", "#{client_name}")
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
	ID            string
	SessionNumber int
	Command       string
	Title         string
	Dead          bool
	Host          string
	Connection    string
	Terminal      string
	Marker        string // Value of the user option requested by ListPanes.
}

// MarkCurrentPane sets a temporary user option and returns a function to clear
// it. Marking is best effort and does nothing outside tmux.
func MarkCurrentPane(ctx context.Context, option, value string) func() {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" || os.Getenv("TMUX") == "" {
		return func() {}
	}

	update := func(flags string, values ...string) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()

		args := []string{"-N", "set-option", flags, "-t", pane, option}
		_, err := run(ctx, append(args, values...)...)

		return err
	}

	if err := update("-p", literalArg(value)); err != nil {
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

// ListPanes skips reconnecting panes whose titles still identify the last
// attached thread. Read the requested marker in the same call.
// A nonempty server ID pins a long-lived caller to its original server.
func ListPanes(ctx context.Context, server, marker string) ([]Pane, error) {
	format := "#{pane_id}\t#{session_id}\t#{pane_dead}\t#{@tm_host}\t#{@tm_connection}\t#{@tm_terminal}\t#{" + marker + "}\t#{pane_current_command}\t#{pane_title}"

	output, err := run(ctx, "-N", "-u", "display-message", "-p", serverFormat, ";",
		"list-panes", "-a", "-f", "#{?@tm_reconnecting,0,1}", "-F", format)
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
			Marker: fields[6], Command: fields[7], Title: fields[8],
		})
	}

	return panes, nil
}

// SwitchPane selects a pane for the given client, or the current client if empty.
func SwitchPane(ctx context.Context, pane, client string) error {
	return switchClient(ctx, pane, client)
}
