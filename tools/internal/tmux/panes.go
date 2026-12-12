// Package tmux manages sessions, windows, panes, and clients.
package tmux

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var errClientCount = errors.New("expected exactly one attached tmux client")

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
	ID            string
	SessionNumber int
	Command       string
	Title         string
	Dead          bool
	Host          string
	Connection    string
	Terminal      string
}

// ListPanes lists panes across all sessions in the current server.
func ListPanes(ctx context.Context) ([]Pane, error) {
	const format = "#{pane_id}\t#{session_id}\t#{pane_dead}\t#{@tm_host}\t#{@tm_connection}\t#{@tm_terminal}\t#{pane_current_command}\t#{pane_title}"

	output, err := run(ctx, "-u", "list-panes", "-a", "-F", format)
	if err != nil {
		return nil, fmt.Errorf("read tmux panes: %w", err)
	}

	var panes []Pane

	for line := range strings.Lines(output) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 8)
		if len(fields) != 8 {
			continue
		}

		sessionNumber, err := strconv.Atoi(strings.TrimPrefix(fields[1], "$"))
		if err != nil {
			continue
		}

		panes = append(panes, Pane{
			ID: fields[0], SessionNumber: sessionNumber, Dead: fields[2] == "1",
			Host: fields[3], Connection: fields[4], Terminal: fields[5],
			Command: fields[6], Title: fields[7],
		})
	}

	return panes, nil
}

// SwitchPane selects a pane for the given client, or the current client if empty.
func SwitchPane(ctx context.Context, pane, client string) error {
	return switchClient(ctx, pane, client)
}
