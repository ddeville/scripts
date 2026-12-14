package tui_test

import (
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/ddeville/scripts/tools/internal/tui"
)

func TestTasksWaitsForCleanup(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var tasks tui.Tasks

		cleanup := make(chan struct{})

		go tasks.Track(func() tea.Msg {
			<-cleanup
			return nil
		})()

		synctest.Wait()

		queued := tasks.Track(func() tea.Msg {
			t.Error("queued command started during shutdown")
			return nil
		})

		var stopped bool

		go func() {
			tasks.Wait()

			stopped = true
		}()

		synctest.Wait()

		if stopped {
			t.Error("shutdown returned before cleanup finished")
		}

		queued()
		close(cleanup)
		synctest.Wait()

		if !stopped {
			t.Fatal("shutdown did not finish after cleanup")
		}
	})
}
