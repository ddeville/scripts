//nolint:testpackage // Exercise both ends of the private protocol without a tmux server.
package daemon

import (
	"errors"
	"net"
	"testing"
	"testing/synctest"

	"github.com/ddeville/scripts/tools/cmd/tmux-agent-status/agents"
)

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
			_, err := roundTrip(client, request{RequireVersion: "new", Partial: true})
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
