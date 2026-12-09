package readmodel

import (
	"sync"
	"time"

	"github.com/bobmcallan/satelle/internal/wire/localpb"
)

var (
	BurstQuiet = 200 * time.Millisecond
	BurstMax   = time.Second
)

const watchBuffer = 16

type notifier struct {
	render func(projectID string) *localpb.WatchResponse

	mu      sync.Mutex
	pending map[string]*burst
	busy    map[string]int
	subs    map[*watcher]struct{}
}

type burst struct {
	first, last time.Time
	timer       *time.Timer
}

type watcher struct {
	projects map[string]bool
	ch       chan *localpb.WatchResponse
	overflow chan struct{}
	once     sync.Once
}

func newNotifier(render func(projectID string) *localpb.WatchResponse) *notifier {
	return &notifier{render: render, pending: map[string]*burst{}, busy: map[string]int{}, subs: map[*watcher]struct{}{}}
}

func (n *notifier) Changed(projectID string) {
	if projectID == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	b := n.pending[projectID]
	if b == nil {
		b = &burst{first: now}
		n.pending[projectID] = b
		b.timer = time.AfterFunc(BurstQuiet, func() { n.fire(projectID) })
	}
	b.last = now
	b.timer.Reset(b.wait(now))
}

func (n *notifier) Hold(projectID string) func() {
	n.mu.Lock()
	n.busy[projectID]++
	n.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			if n.busy[projectID]--; n.busy[projectID] <= 0 {
				delete(n.busy, projectID)
			}
			if b := n.pending[projectID]; b != nil {
				b.timer.Reset(b.wait(time.Now()))
			}
		})
	}
}

func (b *burst) wait(now time.Time) time.Duration {
	return max(0, min(BurstQuiet-now.Sub(b.last), BurstMax-now.Sub(b.first)))
}

func (n *notifier) fire(projectID string) {
	n.mu.Lock()
	b := n.pending[projectID]
	if b == nil {
		n.mu.Unlock()
		return
	}
	now := time.Now()
	d := b.wait(now)
	if n.busy[projectID] > 0 {
		d = BurstMax - now.Sub(b.first)
	}
	if d > 0 {
		b.timer.Reset(d)
		n.mu.Unlock()
		return
	}
	delete(n.pending, projectID)
	subs := make([]*watcher, 0, len(n.subs))
	for w := range n.subs {
		if len(w.projects) == 0 || w.projects[projectID] {
			subs = append(subs, w)
		}
	}
	n.mu.Unlock()
	if len(subs) == 0 {
		return
	}
	resp := n.render(projectID)
	for _, w := range subs {
		select {
		case w.ch <- resp:
		default:
			w.once.Do(func() { close(w.overflow) })
		}
	}
}

func (n *notifier) subscribe(projects []string) *watcher {
	w := &watcher{projects: map[string]bool{}, ch: make(chan *localpb.WatchResponse, watchBuffer), overflow: make(chan struct{})}
	for _, p := range projects {
		w.projects[p] = true
	}
	n.mu.Lock()
	n.subs[w] = struct{}{}
	n.mu.Unlock()
	return w
}

func (n *notifier) unsubscribe(w *watcher) {
	n.mu.Lock()
	delete(n.subs, w)
	n.mu.Unlock()
}
