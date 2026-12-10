package cli

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/syncstate"
)

var followJitter = func(d time.Duration) time.Duration {
	if d < 2 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(d / 2)))
}

func serverFailing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted:
		return true
	}
	return false
}

type serverBackoffs struct {
	mu  sync.Mutex
	dir string
	m   map[string]*serverBackoff
}

func newServerBackoffs(globalDir string) *serverBackoffs {
	return &serverBackoffs{dir: globalDir, m: map[string]*serverBackoff{}}
}

func (s *serverBackoffs) get(server string) *serverBackoff {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.m[server]; ok {
		return b
	}
	b := &serverBackoff{dir: s.dir, server: server, changed: make(chan struct{})}
	if rec, ok, err := syncstate.LoadServerBackoff(s.dir, server); err == nil && ok {
		b.delay, b.until, b.since = rec.Delay, rec.Until, rec.Since
	}
	s.m[server] = b
	return b
}

type serverBackoff struct {
	mu      sync.Mutex
	dir     string
	server  string
	delay   time.Duration
	until   time.Time
	since   time.Time
	probing bool
	periods int
	changed chan struct{}
}

func (b *serverBackoff) broadcastLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *serverBackoff) persistLocked() {
	_ = syncstate.RecordServerBackoff(b.dir, b.server, syncstate.ServerBackoff{Delay: b.delay, Until: b.until, Since: b.since})
}

func (b *serverBackoff) fail(now time.Time) (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Before(b.until) {
		return b.until, false
	}
	if b.delay == 0 {
		b.delay = mirror.FollowBackoffMin
		b.since = now
	} else {
		b.delay = min(2*b.delay, mirror.FollowBackoffMax)
	}
	b.until = now.Add(b.delay + followJitter(b.delay))
	b.probing = false
	b.periods++
	b.persistLocked()
	b.broadcastLocked()
	return b.until, true
}

func (b *serverBackoff) succeed() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.delay == 0 {
		return
	}
	b.delay, b.until, b.since, b.probing = 0, time.Time{}, time.Time{}, false
	b.persistLocked()
	b.broadcastLocked()
}

func (b *serverBackoff) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.probing = false
	b.broadcastLocked()
}

func (b *serverBackoff) turn(now time.Time) (bool, <-chan struct{}, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.delay == 0:
		return false, nil, time.Time{}
	case now.Before(b.until):
		return false, b.changed, b.until
	case b.probing:
		return false, b.changed, time.Time{}
	}
	b.probing = true
	return true, nil, time.Time{}
}

func (b *serverBackoff) state() (time.Duration, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.delay, b.periods
}
