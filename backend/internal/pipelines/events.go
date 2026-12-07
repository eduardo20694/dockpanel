package pipelines

import "sync"

// hub tells watchers that a run changed (its state or its log). A watcher
// keeps at most one pending signal, so bursts of log lines coalesce and a
// slow reader never blocks the executor.
type hub struct {
	mu   sync.Mutex
	subs map[*watcher]struct{}
}

type watcher struct {
	run string // "" watches every run
	ch  chan struct{}
}

func newHub() *hub { return &hub{subs: map[*watcher]struct{}{}} }

func (h *hub) watch(run string) (<-chan struct{}, func()) {
	w := &watcher{run: run, ch: make(chan struct{}, 1)}
	h.mu.Lock()
	h.subs[w] = struct{}{}
	h.mu.Unlock()
	return w.ch, func() {
		h.mu.Lock()
		delete(h.subs, w)
		h.mu.Unlock()
	}
}

func (h *hub) publish(run string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.subs {
		if w.run == "" || w.run == run {
			select {
			case w.ch <- struct{}{}:
			default:
			}
		}
	}
}

// Watch signals when the run changes; with run "" it signals for every run.
// Runs executed by another process (dockerpilot-mcp) are not signalled:
// callers also check on a timer.
func (s *Service) Watch(run string) (<-chan struct{}, func()) {
	return s.st.hub.watch(run)
}
