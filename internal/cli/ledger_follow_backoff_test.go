package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/help"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func pinJitter(t *testing.T) {
	t.Helper()
	j := followJitter
	followJitter = func(time.Duration) time.Duration { return 0 }
	t.Cleanup(func() { followJitter = j })
}

func shortBackoff(t *testing.T) {
	t.Helper()
	pinJitter(t)
	lo, hi := mirror.FollowBackoffMin, mirror.FollowBackoffMax
	mirror.FollowBackoffMin, mirror.FollowBackoffMax = 100*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { mirror.FollowBackoffMin, mirror.FollowBackoffMax = lo, hi })
}

func waitUntil(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestServerFailingClassifiesOnlyTheThreeCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{status.Error(codes.Unavailable, "x"), true},
		{status.Error(codes.DeadlineExceeded, "x"), true},
		{status.Error(codes.ResourceExhausted, "x"), true},
		{fmt.Errorf("probe: %w", context.DeadlineExceeded), true},
		{status.Error(codes.NotFound, "x"), false},
		{status.Error(codes.Unauthenticated, "x"), false},
		{status.Error(codes.PermissionDenied, "x"), false},
		{status.Error(codes.Unimplemented, "x"), false},
		{status.Error(codes.Internal, "x"), false},
		{context.Canceled, false},
		{errors.New("stream closed by the server"), false},
		{nil, false},
	} {
		if got := serverFailing(c.err); got != c.want {
			t.Errorf("serverFailing(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

func TestBackoffDoublesToTheCapWithJitter(t *testing.T) {
	t.Run("doubling", func(t *testing.T) {
		pinJitter(t)
		b := newServerBackoffs(t.TempDir()).get("https://s.example")
		now := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
		var got []time.Duration
		for range 7 {
			until, started := b.fail(now, 0)
			if !started {
				t.Fatalf("a failure at the period's end started no period")
			}
			d, _ := b.state()
			got = append(got, d)
			now = until
		}
		want := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 5 * time.Minute, 5 * time.Minute}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("delays %v, want %v", got, want)
		}
	})
	t.Run("jitter", func(t *testing.T) {
		d := 40 * time.Second
		seen := map[time.Duration]bool{}
		for range 1000 {
			j := followJitter(d)
			if j < 0 || j >= d/2 {
				t.Fatalf("jitter %s outside [0, %s)", j, d/2)
			}
			seen[j] = true
		}
		if len(seen) < 2 {
			t.Errorf("1000 jitter samples were all %v", seen)
		}
		b := newServerBackoffs(t.TempDir()).get("https://s.example")
		now := time.Now()
		for range 7 {
			until, _ := b.fail(now, 0)
			delay, _ := b.state()
			if wait := until.Sub(now); wait < delay || wait >= delay+delay/2 {
				t.Errorf("wait %s for delay %s, want [%s, %s)", wait, delay, delay, delay+delay/2)
			}
			now = until
		}
	})
}

func TestFollowBackoffHonoursRetryAfterFloor(t *testing.T) {
	pinJitter(t)
	now := time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)
	b := newServerBackoffs(t.TempDir()).get("https://s.example")
	if until, _ := b.fail(now, 20*time.Minute); until.Before(now.Add(20 * time.Minute)) {
		t.Errorf("a Retry-After of 20m opened a period until %s, want at least %s", until, now.Add(20*time.Minute))
	}
	if d, _ := b.state(); d != mirror.FollowBackoffMin {
		t.Errorf("the floor changed the doubling delay to %s, want %s", d, mirror.FollowBackoffMin)
	}
	fresh := newServerBackoffs(t.TempDir()).get("https://s.example")
	if until, _ := fresh.fail(now, 0); !until.Equal(now.Add(mirror.FollowBackoffMin)) {
		t.Errorf("no Retry-After opened a period until %s, want %s", until, now.Add(mirror.FollowBackoffMin))
	}
}

func TestBackoffResetsOnlyOnAnAnsweredProbe(t *testing.T) {
	pinJitter(t)
	dir := t.TempDir()
	const server = "https://s.example"
	b := newServerBackoffs(dir).get(server)
	t0 := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	until, _ := b.fail(t0, 0)
	again, started := b.fail(t0.Add(time.Second), 0)
	if started || !again.Equal(until) {
		t.Errorf("a failure inside the open period started one: until %s, was %s", again, until)
	}
	if d, n := b.state(); d != mirror.FollowBackoffMin || n != 1 {
		t.Errorf("delay %s over %d period(s) after two failures in one period", d, n)
	}
	if probe, wake, at := b.turn(t0.Add(time.Second)); probe || wake == nil || !at.Equal(until) {
		t.Errorf("turn inside the period = (%v, %v, %s), want a wait until %s", probe, wake != nil, at, until)
	}
	if probe, _, _ := b.turn(until); !probe {
		t.Fatal("the period's end handed out no probe")
	}
	if probe, wake, at := b.turn(until); probe || wake == nil || !at.IsZero() {
		t.Errorf("a second turn got (%v, %v, %s), want a wait on the one probe", probe, wake != nil, at)
	}
	b.release()
	if probe, _, _ := b.turn(until); !probe {
		t.Error("a released probe was not handed out again")
	}
	if rec, ok, err := syncstate.LoadServerBackoff(dir, server); err != nil || !ok || !rec.Until.Equal(until) {
		t.Errorf("disk record = (%+v, %v, %v), want until %s", rec, ok, err, until)
	}
	if d, _ := newServerBackoffs(dir).get(server).state(); d != mirror.FollowBackoffMin {
		t.Errorf("a restarted follow seeded delay %s, want %s", d, mirror.FollowBackoffMin)
	}
	b.succeed()
	if d, _ := b.state(); d != 0 {
		t.Errorf("delay %s after an answered probe, want 0", d)
	}
	if probe, wake, _ := b.turn(until); probe || wake != nil {
		t.Error("a healthy server still waits or probes")
	}
	if rec, ok, err := syncstate.LoadServerBackoff(dir, server); err != nil || ok {
		t.Errorf("disk record after an answered probe = (%+v, %v, %v), want none", rec, ok, err)
	}
}

func TestFollowBacksOffWhileTheProbeFails(t *testing.T) {
	shortFollowTimings(t)
	shortBackoff(t)
	srv := fakeserver.Start(t, testToken)
	newMachine(t)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	f, out := followerHere(t, binding{})
	srv.FailMethods("Heads")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.subscribeLoop(ctx) }()
	defer func() { cancel(); <-done }()

	waitUntil(t, "the shared delay reaches the cap", 3*time.Second, func() bool {
		d, _ := f.backoff.state()
		return d == mirror.FollowBackoffMax
	})
	if !strings.Contains(out.String(), "backing off until") {
		t.Errorf("no backoff line:\n%s", out.String())
	}
	if n := strings.Count(out.String(), "subscribed to satelle.dev"); n != 1 {
		t.Errorf("%d subscription(s) while the probe failed, want 1 (the backoff probes, never re-subscribes):\n%s", n, out.String())
	}
	if _, ok, _ := syncstate.LoadServerBackoff(config.GlobalDir(), srv.URL); !ok {
		t.Error("no backoff record on disk while the server fails")
	}

	srv.FailMethods()
	waitUntil(t, "an answered probe resets the backoff", 3*time.Second, func() bool {
		d, _ := f.backoff.state()
		return d == 0
	})
	if _, ok, _ := syncstate.LoadServerBackoff(config.GlobalDir(), srv.URL); ok {
		t.Error("the backoff record outlived an answered probe")
	}
	waitUntil(t, "follow connects again", 3*time.Second, func() bool {
		return strings.Contains(out.String(), "connected: satelle.dev answered")
	})
}

func TestReconnectPassWaitsForTheFirstAnsweredProbe(t *testing.T) {
	shortFollowTimings(t)
	shortBackoff(t)
	followSteady = 600 * time.Millisecond
	srv := fakeserver.Start(t, testToken)
	newMachine(t)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	f, out := followerHere(t, binding{})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); f.subscribeLoop(ctx) }()
	go func() { defer wg.Done(); f.passLoop(ctx) }()
	defer func() { cancel(); wg.Wait() }()

	attempt := func() time.Time { return syncStateOf(t).SyncLastAttempt }
	for round := 1; round <= 2; round++ {
		waitUntil(t, fmt.Sprintf("subscription %d", round), 5*time.Second, func() bool {
			return strings.Count(out.String(), "subscribed to satelle.dev") >= round
		})
		before := attempt()
		deadline := time.Now().Add(5 * time.Second)
		for !syncStateOf(t).FollowConnected {
			if !attempt().Equal(before) {
				t.Fatalf("round %d: a sync pass ran on the reconnect before the first answered probe:\n%s", round, out.String())
			}
			if time.Now().After(deadline) {
				t.Fatalf("round %d: never connected:\n%s", round, out.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
		waitUntil(t, fmt.Sprintf("round %d: the pass after the first answered probe", round), 3*time.Second, func() bool {
			return attempt().After(before)
		})
		if round == 1 {
			srv.FailMethods("Heads")
			waitUntil(t, "the probe fails", 3*time.Second, func() bool {
				return strings.Contains(out.String(), "liveness probe failed")
			})
			srv.FailMethods()
		}
	}
}

func TestProjectsOfOneServerShareOneBackoff(t *testing.T) {
	shortBackoff(t)
	srv := fakeserver.Start(t, testToken)
	srv.SetDown(true)
	newMachine(t)
	backoffs := newServerBackoffs(config.GlobalDir())
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for _, p := range []string{"p1", "p2", "p3"} {
		f, _ := followerHere(t, binding{Server: srv.URL, Project: p})
		f.backoff = backoffs.get(srv.URL)
		wg.Add(1)
		go func() { defer wg.Done(); f.subscribeLoop(ctx) }()
	}
	wg.Wait()
	chain := 0
	for _, c := range srv.Calls() {
		if strings.Contains(c.Method, "Chain/") {
			chain++
		}
	}
	_, periods := backoffs.get(srv.URL).state()
	if periods < 3 {
		t.Errorf("%d backoff period(s) in 2.5s, want the shared delay to double at least twice", periods)
	}
	if chain > 3+periods {
		t.Errorf("%d Chain call(s) over %d period(s), want at most one per project before the first period and one per period after", chain, periods)
	}
}

func TestFollowBackoffContract(t *testing.T) {
	root := NewRootCmd()
	follow, _, err := root.Find([]string{"ledger", "follow"})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Join(strings.Fields(follow.Long), " ")
	for _, want := range []string{"Unavailable, DeadlineExceeded or ResourceExhausted", "5 minutes", "jitter", "first successful probe"} {
		if !strings.Contains(long, want) {
			t.Errorf("satelle ledger follow --help does not say %q", want)
		}
	}
	if strings.Contains(long, "at most 2 seconds") {
		t.Error("satelle ledger follow --help still states the 2 second re-dial")
	}
	tp, ok := help.Get("ledger-store")
	if !ok {
		t.Fatal("no help topic ledger-store")
	}
	flat := strings.Join(strings.Fields(tp.Body), " ")
	if !strings.Contains(flat, "backoff") || strings.Contains(flat, "re-dialled within 2 seconds") || strings.Contains(flat, "reconnect run the same pass") {
		t.Error("satelle help ledger-store does not state the follow backoff")
	}
	for _, path := range [][]string{{"ledger", "autosync"}, {"service"}, {"service", "refresh"}, {"ledger"}, {"project", "bind"}} {
		c, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("%v: %v", path, err)
		}
		if !strings.Contains(c.Long, "backoff") && !strings.Contains(c.Long, "backs off") {
			t.Errorf("satelle %s --help does not name a server in follow backoff", strings.Join(path, " "))
		}
	}
	pt, ok := help.Get("projects")
	if !ok || !strings.Contains(pt.Body, "backoff") {
		t.Error("satelle help projects does not name a server in follow backoff")
	}
}
