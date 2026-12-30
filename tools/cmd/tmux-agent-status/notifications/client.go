package notifications

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mitchellh/go-ps"

	"github.com/ddeville/scripts/tools/internal/tmux"
)

type client struct {
	name    string
	pane    string
	pid     int
	focused bool
	active  int64
}

func desktopClient(ctx context.Context, server string) client {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// I/e reads each attached client's environment. A session may contain
	// variables from a different client, even one that has since detached.
	const (
		local  = "#{?#{I/e:SSH_CONNECTION},0,#{?#{I/e:SSH_TTY},0," + desktopFilter + "}}"
		format = "#{client_name}\t#{client_pid}\t#{pane_id}\t#{client_flags}\t#{client_activity}"
	)

	pid, socket, _ := strings.Cut(server, "\t")

	output, err := tmux.RunOnSocket(ctx, socket, "-N", "display-message", "-p", "#{pid}", ";", "list-clients", "-f", local, "-F", format)
	if err != nil {
		return client{}
	}

	current, lines, _ := strings.Cut(output, "\n")
	if current != pid || lines == "" {
		return client{}
	}

	return selectClient(ctx, lines)
}

type applications struct {
	parents map[int]int
	count   map[int]int
}

func desktopApps(data []byte) applications {
	var apps []struct {
		PID int `json:"pid"`
	}

	if err := json.Unmarshal(data, &apps); err != nil {
		return applications{}
	}

	processes, err := ps.Processes()
	if err != nil {
		return applications{}
	}

	parents := make(map[int]int, len(processes))
	for _, p := range processes {
		parents[p.Pid()] = p.PPid()
	}

	count := make(map[int]int, len(apps))
	for _, app := range apps {
		count[app.PID]++
	}

	return applications{parents: parents, count: count}
}

// owner finds the closest GUI ancestor, skipping shells and terminal wrappers.
func (apps applications) owner(pid int) int {
	for ; pid > 1; pid = apps.parents[pid] {
		if apps.count[pid] > 0 {
			return pid
		}
	}

	return 0
}

func chooseClient(lines string, targetPID func(int) int) client {
	var best client

	for line := range strings.Lines(lines) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(fields) != 5 {
			continue
		}

		flags := strings.Split(fields[3], ",")
		if slices.Contains(flags, "control-mode") || slices.Contains(flags, "read-only") {
			continue
		}

		pid, _ := strconv.Atoi(fields[1])

		target := targetPID(pid)
		if target == 0 {
			continue
		}

		focused := slices.Contains(flags, "focused")

		active, _ := strconv.ParseInt(fields[4], 10, 64)
		if best.name == "" || focused && !best.focused || focused == best.focused && active > best.active {
			best = client{name: fields[0], pane: fields[2], pid: target, focused: focused, active: active}
		}
	}

	return best
}
