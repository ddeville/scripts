package daemon

import (
	"fmt"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
)

// The private snapshot extends the public status JSON with picker metadata.
// Its agents field replaces the embedded list, keeping each session with its row.
type wireSnapshot struct {
	agents.Snapshot

	At      time.Time   `json:"at"`
	Pending bool        `json:"pending,omitempty"`
	Agents  []wireAgent `json:"agents"`
}

type wireAgent struct {
	agents.Agent

	Session *int `json:"session_number"` // Zero is a valid tmux session.
}

func snapshotForWire(data agents.Snapshot) *wireSnapshot {
	rows := make([]wireAgent, len(data.Agents))
	for i, a := range data.Agents {
		rows[i] = wireAgent{Agent: a, Session: new(a.SessionNumber)}
	}

	data.Agents = nil

	return &wireSnapshot{Snapshot: data, At: data.At, Pending: data.Pending, Agents: rows}
}

func (s *wireSnapshot) decode() agents.Snapshot {
	if s.At.IsZero() || s.Agents == nil || s.Counts == nil || s.IDs == nil {
		return agents.Unavailable(fmt.Errorf("%w: incomplete snapshot", errMonitor))
	}

	data := s.Snapshot
	data.At, data.Pending = s.At, s.Pending
	data.Agents = make([]agents.Agent, len(s.Agents))

	for i, row := range s.Agents {
		if row.ID == "" || row.Session == nil || *row.Session < 0 {
			return agents.Unavailable(fmt.Errorf("%w: invalid agent or session at row %d", errMonitor, i))
		}

		row.SessionNumber = *row.Session
		data.Agents[i] = row.Agent
	}

	switch data.Connection.Status {
	case "connected":
	case "unavailable":
		if data.Connection.Error == nil {
			return agents.Unavailable(fmt.Errorf("%w: missing connection error", errMonitor))
		}

		data.Err = fmt.Errorf("%w: %s", errMonitor, *data.Connection.Error)
	default:
		return agents.Unavailable(fmt.Errorf("%w: invalid connection status", errMonitor))
	}

	return data
}
