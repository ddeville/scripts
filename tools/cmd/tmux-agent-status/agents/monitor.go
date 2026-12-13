package agents

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ddeville/scripts/tools/internal/tmux"
)

// Monitor publishes immutable snapshots as individual destinations refresh.
type Monitor struct {
	mu      sync.Mutex
	workers map[source]*worker
	current Snapshot
	changed chan struct{}
	ready   chan struct{}
	wg      sync.WaitGroup
}

// NewMonitor starts with no results until the first tmux scan.
func NewMonitor() *Monitor {
	return &Monitor{workers: make(map[source]*worker), changed: make(chan struct{}), ready: make(chan struct{})}
}

// Run tracks panes for the lifetime of this tmux server.
func (m *Monitor) Run(ctx context.Context, server string) error {
	ctx, cancel := context.WithCancel(ctx)

	defer m.wg.Wait()
	defer cancel()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()

	for {
		scan, stop := context.WithTimeout(ctx, 3*time.Second)
		panes, err := tmux.ListServerPanes(scan, server)

		stop()

		if err != nil {
			return fmt.Errorf("scan panes: %w", err)
		}

		m.reconcile(ctx, sources(panes))

		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (m *Monitor) reconcile(ctx context.Context, groups map[source][]tmux.Pane) {
	m.mu.Lock()
	defer m.mu.Unlock()

	changed := false

	for s, w := range m.workers {
		if _, ok := groups[s]; !ok {
			delete(m.workers, s)
			w.cancel()

			changed = true
		}
	}

	for s, panes := range groups {
		if w := m.workers[s]; w != nil {
			if !slices.Equal(panes, w.panes) {
				w.panes = panes
				select {
				case w.wake <- struct{}{}:
				default:
				}
			}

			continue
		}

		child, cancel := context.WithCancel(ctx)
		w := &worker{
			source: s, monitor: m, panes: panes, cancel: cancel, done: child.Done(),
			wake: make(chan struct{}, 1), details: make(chan detailRequest),
		}
		m.workers[s] = w
		m.wg.Go(func() { w.run(child) })

		changed = true
	}

	if changed || len(groups) == 0 {
		m.publish()
	}
}

func (m *Monitor) publish() {
	var (
		results  []Snapshot
		failures []error
	)

	for s, w := range m.workers {
		if w.err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", cmp.Or(s.host, "local"), w.err))
		} else if w.latest != nil {
			results = append(results, *w.latest)
		}
	}

	if m.current.At.IsZero() {
		close(m.ready)
	}

	m.current = combine(results, failures)
	m.current.Pending = len(results)+len(failures) < len(m.workers)
	close(m.changed)
	m.changed = make(chan struct{})
}

// Next waits for a newer snapshot. Interactive clients can display the first
// available agents while slower destinations are still connecting.
func (m *Monitor) Next(ctx context.Context, after time.Time, partial bool) (Snapshot, error) {
	for {
		m.mu.Lock()
		data, changed := m.current, m.changed
		m.mu.Unlock()

		if !data.At.IsZero() && !data.At.Equal(after) && (!data.Pending || partial && len(data.Agents) > 0) {
			return data, nil
		}

		select {
		case <-ctx.Done():
			return Snapshot{}, fmt.Errorf("wait for agents: %w", ctx.Err())
		case <-changed:
		}
	}
}
