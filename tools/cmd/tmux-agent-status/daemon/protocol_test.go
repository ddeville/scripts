//nolint:testpackage // Exercise both ends of the private protocol without a tmux server.
package daemon

import (
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"slices"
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

	slices.Reverse(original.Agents)

	if got := received.Snapshot.decode(); !reflect.DeepEqual(got, original) {
		t.Fatalf("snapshot after reordering = %+v, want %+v", got, original)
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

		handle(t.Context(), server, agents.NewMonitor(), "new", func() { t.Error("watcher stopped the new daemon") }, nil)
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
		synctest.Test(t, func(t *testing.T) {
			client, server := net.Pipe()
			defer func() { _ = server.Close() }()

			var (
				got response
				err error
			)

			go func() {
				defer func() { _ = client.Close() }()

				got, err = roundTrip(client, hello{Version: "current"}, request{Detail: "box#id"})
			}()

			in, out := json.NewDecoder(server), json.NewEncoder(server)

			var greeting hello
			if err := in.Decode(&greeting); err != nil {
				t.Fatal(err)
			}

			if err := out.Encode(greeting); err != nil {
				t.Fatal(err)
			}

			var req request
			if err := in.Decode(&req); err != nil || req.Detail != "box#id" {
				t.Fatalf("remote detail request = %+v, %v", req, err)
			}

			if err := out.Encode(response{Detail: &agents.Details{ID: id}}); err != nil {
				t.Fatal(err)
			}

			synctest.Wait()

			if id == "box#id" {
				if err != nil || got.Detail == nil || got.Detail.ID != id {
					t.Fatalf("matching remote detail = %+v, %v", got, err)
				}
			} else if !errors.Is(err, errMonitor) {
				t.Fatalf("expected rejection of local detail, got %+v, %v", got, err)
			}
		})
	}
}

func TestUpgradeWaitsForShutdown(t *testing.T) { //nolint:paralleltest // Uses the same first-attempt flag as the watcher test.
	t.Cleanup(func() { attempted.Store(false) })

	first := clientHello()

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
		}, nil)

		result := make(chan error, 1)

		go func() {
			_, err := roundTrip(client, first, request{Snapshot: &snapshotRequest{Partial: true}})
			result <- err
		}()

		select {
		case <-stopping:
		case err := <-result:
			t.Fatalf("first client did not request daemon shutdown: %v", err)
		}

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
