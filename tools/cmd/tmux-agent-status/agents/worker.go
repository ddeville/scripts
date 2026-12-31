package agents

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/codex"
	"github.com/ddeville/scripts/tools/internal/tmux"
)

// One worker owns all sequential app-server requests for its destination.
type worker struct {
	source  source
	monitor *Monitor
	cancel  context.CancelFunc
	done    <-chan struct{}
	wake    chan struct{}
	details chan detailRequest

	// Protected by monitor.mu. Network operations never hold this lock.
	panes  []tmux.Pane
	latest *Snapshot
	err    error
}

type detailRequest struct {
	id    string
	reply chan detailResult
}

type detailResult struct {
	data Details
	err  error
}

func (w *worker) update(data *Snapshot, err error) {
	m := w.monitor
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.workers[w.source] == w {
		w.latest, w.err = data, err

		m.publish()
	}
}

func (w *worker) run(ctx context.Context) {
	var probeAt time.Time

	for ctx.Err() == nil {
		probe := !time.Now().Before(probeAt)

		err := w.source.query(ctx, probe, func(client *codex.Client, keep bool) error {
			if probe && !keep {
				probeAt = time.Now().Add(30 * time.Second)
			}

			return w.collect(ctx, client, keep)
		})
		if err != nil && ctx.Err() == nil {
			w.update(nil, err)
		}

		// When no slot is available, release the management lock between polls.
		_ = w.wait(ctx, nil, time.After(time.Second))
	}
}

func (w *worker) collect(ctx context.Context, client *codex.Client, keep bool) error {
	for ctx.Err() == nil {
		w.monitor.mu.Lock()
		panes := w.panes
		w.monitor.mu.Unlock()

		var data Snapshot

		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := data.readAgents(read, client, w.source.host, panes)

		cancel()

		if err != nil {
			return err
		}

		w.update(&data, nil)

		if !keep {
			return nil
		}

		if err := w.wait(ctx, client, time.After(5*time.Second)); err != nil {
			return err
		}
	}

	return nil
}

// A nil client means the worker is between short queries or reconnecting.
// In that case a detail request borrows the management slot itself.
func (w *worker) wait(ctx context.Context, client *codex.Client, refresh <-chan time.Time) error {
	var changed, done <-chan struct{}
	if client != nil {
		changed, done = client.Changed(), client.Done()
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-done:
			return fmt.Errorf("lost Codex connection: %w", client.Err())
		case <-changed:
			return nil
		case <-w.wake:
			return nil
		case <-refresh:
			return nil
		case req := <-w.details:
			if client == nil {
				req.reply <- w.source.detail(ctx, req.id)
			} else {
				d, err := readDetails(ctx, client, req.id)
				req.reply <- detailResult{d, err}
			}
		}
	}
}

func (s source) detail(ctx context.Context, id string) detailResult {
	var result detailResult

	result.err = s.query(ctx, false, func(client *codex.Client, _ bool) error {
		data, err := readDetails(ctx, client, id)
		result.data = data

		return err
	})

	return result
}

// Details routes a remote ID only to a worker with a matching managed pane.
// Local detail queries are also usable without a running Codex pane.
func (m *Monitor) Details(ctx context.Context, id string) (Details, error) {
	select {
	case <-ctx.Done():
		return Details{}, fmt.Errorf("wait for pane scan: %w", ctx.Err())
	case <-m.ready:
	}

	host, thread := splitID(id)

	w := m.findWorker(host, thread)
	if w == nil {
		if host != "" {
			return Details{}, ErrPaneMatch
		}

		result := source{}.detail(ctx, id)

		return result.data, result.err
	}

	req := detailRequest{id: id, reply: make(chan detailResult, 1)}

	select {
	case <-ctx.Done():
		return Details{}, fmt.Errorf("request details: %w", ctx.Err())
	case <-w.done:
		return Details{}, ErrPaneMatch
	case w.details <- req:
	}

	select {
	case <-ctx.Done():
		return Details{}, fmt.Errorf("read details: %w", ctx.Err())
	case <-w.done:
		return Details{}, ErrPaneMatch
	case result := <-req.reply:
		return result.data, result.err
	}
}

func (m *Monitor) findWorker(host, thread string) *worker {
	m.mu.Lock()
	defer m.mu.Unlock()

	for s, w := range m.workers {
		if s.host == host {
			for _, p := range w.panes {
				_, prefix := paneThread(p)
				if prefix != "" && strings.HasPrefix(thread, prefix) {
					return w
				}
			}
		}
	}

	return nil
}
