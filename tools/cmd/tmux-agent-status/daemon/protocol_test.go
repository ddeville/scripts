//nolint:testpackage // Exercise both ends of the private protocol without a tmux server.
package daemon

import (
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
)

func TestSnapshotKeepsSessionWithAgent(t *testing.T) {
	t.Parallel()

	warning := "box: offline"
	original := agents.Snapshot{
		SchemaVersion: 1, At: time.Unix(1700000000, 123456789).UTC(), Pending: true,
		Connection: agents.Connection{Status: "connected", Error: &warning},
		Counts:     map[string]int{"total": 2}, IDs: []string{"local", "dev#remote"},
		Agents: []agents.Agent{
			{ID: "local", SessionNumber: 0, Panes: []string{"%1"}},
			{ID: "dev#remote", Host: "dev", SessionNumber: 17, Panes: []string{"%3"}},
		},
	}
	wire := snapshotForWire(original)
	wire.Agents[0], wire.Agents[1] = wire.Agents[1], wire.Agents[0]

	encoded, err := json.Marshal(response{Version: "build", Snapshot: wire})
	if err != nil {
		t.Fatal(err)
	}

	var received response
	if err := json.Unmarshal(encoded, &received); err != nil {
		t.Fatal(err)
	}

	got := received.Snapshot.decode()
	if !reflect.DeepEqual(got.Agents, []agents.Agent{original.Agents[1], original.Agents[0]}) ||
		!got.At.Equal(original.At) || !got.Pending || got.Err != nil || !reflect.DeepEqual(got.Connection, original.Connection) {
		t.Fatalf("unexpected snapshot after reordering: %+v", got)
	}

	received.Snapshot.Agents[1].Session = nil
	if invalid := received.Snapshot.decode(); invalid.Err == nil || len(invalid.Agents) != 0 {
		t.Fatalf("accepted missing session as session zero: %+v", invalid)
	}
}

func TestInvalidRequestsCannotReplaceMonitor(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		`{"require_version":"other"}`,
		`{"require_version":"other","snapshot":{},"detail":"id"}`,
		`{"require_version":"other","snapshot":{"unknown":true}}`,
	} {
		client, server := net.Pipe()
		go handle(t.Context(), server, agents.NewMonitor(), "current", func() { t.Error("unexpected shutdown") })

		if _, err := client.Write([]byte(input)); err != nil {
			t.Fatal(err)
		}

		var reply response

		err := json.NewDecoder(client).Decode(&reply)
		_ = client.Close()

		if err != nil || reply.Error == "" || reply.Version != "current" {
			t.Fatalf("got %+v, %v for %s", reply, err, input)
		}
	}
}

func TestReplyMatchesRequest(t *testing.T) {
	t.Parallel()

	req := request{Detail: "dev#id"}

	detail := &agents.Details{ID: "dev#id"}
	if !(response{Detail: detail}).matches(req) {
		t.Fatal("matching thread rejected")
	}

	for _, reply := range []response{
		{Detail: &agents.Details{ID: "id"}},
		{Snapshot: &wireSnapshot{}},
		{Detail: detail, Snapshot: &wireSnapshot{}},
		{Detail: detail, Error: "unavailable"},
	} {
		if reply.matches(req) {
			t.Fatalf("accepted mismatched reply: %+v", reply)
		}
	}
}

func TestUpgradeWaitsForShutdown(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = client.Close() }()

		stopping := make(chan struct{})
		stopped := make(chan struct{})
		// The old monitor has no snapshot yet. The version check must run
		// before waiting for agents, even on a long-lived picker request.
		go handle(t.Context(), server, agents.NewMonitor(), "old", func() {
			close(stopping)
			<-stopped
		})

		result := make(chan error, 1)

		go func() {
			_, err := roundTrip(client, request{RequireVersion: "new", Snapshot: &snapshotRequest{Partial: true}})
			result <- err
		}()

		<-stopping
		synctest.Wait()

		select {
		case err := <-result:
			t.Fatalf("client returned before the old socket was released: %v", err)
		default:
		}

		close(stopped)

		if err := <-result; !errors.Is(err, errReplacing) {
			t.Fatalf("expected the client to reconnect, got %v", err)
		}
	})
}
