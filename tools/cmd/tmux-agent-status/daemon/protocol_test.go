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

	encoded, err := json.Marshal(response{Snapshot: wire})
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

func TestWatcherYieldsAfterFailedFirstPoll(t *testing.T) {
	t.Setenv("PATH", "")
	t.Cleanup(func() { attempted.Store(false) })

	if first := Snapshot(t.Context(), time.Time{}, true); first.Err == nil {
		t.Fatal("expected the first poll to fail without tmux")
	}

	client, server := net.Pipe()
	defer func() { _ = client.Close() }()

	done := make(chan struct{})
	go func() {
		defer close(done)

		handle(t.Context(), server, agents.NewMonitor(), "new", func() { t.Error("watcher stopped the new daemon") })
	}()

	_, err := roundTrip(client, clientHello(), request{Snapshot: &snapshotRequest{Partial: true}})

	<-done

	if !errors.Is(err, ErrVersionChanged) {
		t.Fatalf("expected stale watcher to exit, got %v", err)
	}
}

func TestRoundTripKeepsLocalAndRemoteDetailsSeparate(t *testing.T) {
	t.Parallel()

	// Both daemons can have a thread with the same ID.
	for _, id := range []string{"box#id", "id"} {
		client, server := net.Pipe()
		if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}

		go func() {
			defer func() { _ = server.Close() }()

			in, out := json.NewDecoder(server), json.NewEncoder(server)

			detail := &agents.Details{ID: id}
			for _, reply := range []any{hello{Version: "current"}, response{Detail: detail}} {
				if err := in.Decode(new(json.RawMessage)); err != nil {
					return
				}

				if err := out.Encode(reply); err != nil {
					return
				}
			}
		}()

		req := request{Detail: "box#id"}
		got, err := roundTrip(client, hello{Version: "current"}, req)
		_ = client.Close()

		if id == req.Detail {
			if err != nil || got.Detail == nil || got.Detail.ID != id {
				t.Fatalf("matching remote detail = %+v, %v", got, err)
			}
		} else if !errors.Is(err, errMonitor) {
			t.Fatalf("expected rejection of local detail, got %+v, %v", got, err)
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
			_, err := roundTrip(client, hello{Version: "new", Replace: true}, request{Snapshot: &snapshotRequest{Partial: true}})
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
