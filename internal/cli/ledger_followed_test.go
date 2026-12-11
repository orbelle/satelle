package cli

import (
	"bytes"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/help"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func thisRepoRoot(t *testing.T) (repo, string) {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	return r, uiRepoRoot(r)
}

func seedFollow(t *testing.T, p procgroup.Proc, connected bool, beat time.Time) {
	t.Helper()
	_, root := thisRepoRoot(t)
	if err := syncstate.RecordFollow(config.GlobalDir(), root, p.PID, p.Start, connected, beat); err != nil {
		t.Fatal(err)
	}
}

func followerHere(t *testing.T, b binding) (*follower, *lockedBuf) {
	t.Helper()
	r, _ := thisRepoRoot(t)
	if b == (binding{}) {
		var ok bool
		var err error
		if b, ok, err = loadBinding(r); err != nil || !ok {
			t.Fatalf("binding: ok=%v err=%v", ok, err)
		}
	}
	buf := &lockedBuf{}
	return &follower{out: &followOut{w: buf}, path: r.Tree, r: r, b: b, trigger: make(chan struct{}, 1), backoff: newServerBackoffs(config.GlobalDir()).get(b.Server)}, buf
}

func TestTimerMakesNoStoreCallForAFollowedProject(t *testing.T) {
	srv := fakeserver.Start(t, testToken)
	a, _ := boundPair(t, srv)
	autosync(t, a)
	base := syncStateOf(t)
	parts, err := a.ms.ListPartitions(context.Background())
	if err != nil || len(parts) != 1 {
		t.Fatalf("satelled partitions = %d, %v; want 1", len(parts), err)
	}
	key := parts[0].RepoKey
	agePartition(t, a, key)
	file := staleHarness(t, a.dir, hook.Claude)
	seedFollow(t, procgroup.Self(), true, time.Now())
	id := createID(t, "story", "create", "--title", "written while followed", "--criteria", "c")

	calls := len(srv.Calls())
	out := autosync(t, a)

	if n := len(srv.Calls()); n != calls {
		t.Errorf("the followed pass made %d store call(s): %+v", n-calls, srv.Calls()[calls:])
	}
	if !strings.Contains(out, "skipped sync: satelle ledger follow is connected") {
		t.Errorf("the pass does not say it skipped:\n%s", out)
	}
	if _, _, ok := serverItem(t, srv, id); ok {
		t.Errorf("the store holds %s though the timer skipped the project", id)
	}
	st := syncStateOf(t)
	if st.TimerSkipped != followSkipReason || st.TimerPassAt.IsZero() {
		t.Errorf("timer record %q at %s, want %q", st.TimerSkipped, st.TimerPassAt, followSkipReason)
	}
	if st.SyncPushed != base.SyncPushed || st.SyncPulled != base.SyncPulled || !st.SyncLastAttempt.Equal(base.SyncLastAttempt) {
		t.Errorf("the skipped pass rewrote follow's pass record: %+v, was %+v", st, base)
	}
	if !strings.Contains(out, file+": refreshed claude hooks") {
		t.Errorf("the followed pass did not refresh the hooks:\n%s", out)
	}
	if partitionOn(t, a, key).Stale(time.Now()) {
		t.Errorf("the followed pass did not confirm satelled's mirror")
	}
}

func TestTimerSkipsAServerInFollowBackoff(t *testing.T) {
	srv := fakeserver.Start(t, testToken)
	a, _ := boundPair(t, srv)
	autosync(t, a)
	parts, err := a.ms.ListPartitions(context.Background())
	if err != nil || len(parts) != 1 {
		t.Fatalf("satelled partitions = %d, %v; want 1", len(parts), err)
	}
	key := parts[0].RepoKey
	agePartition(t, a, key)
	file := staleHarness(t, a.dir, hook.Claude)
	now := time.Now()
	if err := syncstate.RecordServerBackoff(config.GlobalDir(), srv.URL, syncstate.ServerBackoff{Delay: time.Minute, Until: now.Add(time.Minute), Since: now}); err != nil {
		t.Fatal(err)
	}

	calls := len(srv.Calls())
	out := autosync(t, a)

	if n := len(srv.Calls()); n != calls {
		t.Errorf("the pass made %d store call(s) to a server in follow backoff: %+v", n-calls, srv.Calls()[calls:])
	}
	if !strings.Contains(out, "skipped sync: satelle ledger follow backs off from a failing satelle.dev until") {
		t.Errorf("the pass does not say it skipped for the backoff:\n%s", out)
	}
	if st := syncStateOf(t); st.TimerSkipped != followBackoffReason {
		t.Errorf("timer record %q, want %q", st.TimerSkipped, followBackoffReason)
	}
	if !strings.Contains(out, file+": refreshed claude hooks") {
		t.Errorf("the skipped pass did not refresh the hooks:\n%s", out)
	}
	if partitionOn(t, a, key).Stale(time.Now()) {
		t.Errorf("the skipped pass did not confirm satelled's mirror")
	}

	if err := syncstate.RecordServerBackoff(config.GlobalDir(), srv.URL, syncstate.ServerBackoff{Delay: time.Minute, Until: time.Now().Add(-time.Second), Since: now}); err != nil {
		t.Fatal(err)
	}
	calls = len(srv.Calls())
	out = autosync(t, a)
	if n := len(srv.Calls()); n == calls {
		t.Errorf("the pass after the backoff period ended made no store call:\n%s", out)
	}
	if st := syncStateOf(t); st.TimerSkipped != "" {
		t.Errorf("timer record %q after the backoff period ended, want a full pass", st.TimerSkipped)
	}
}

func shortFollowTimings(t *testing.T) {
	t.Helper()
	steady, beat, probe := followSteady, mirror.FollowBeat, mirror.FollowProbeTimeout
	followSteady, mirror.FollowBeat, mirror.FollowProbeTimeout = 100*time.Millisecond, 200*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { followSteady, mirror.FollowBeat, mirror.FollowProbeTimeout = steady, beat, probe })
}

func everConnected(t *testing.T, f *follower, stop func(connected bool) bool) bool {
	t.Helper()
	_, root := thisRepoRoot(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.subscribeLoop(ctx) }()
	defer func() { cancel(); <-done }()
	seen := false
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return seen
		case <-tick.C:
		}
		st, _, _ := syncstate.Load(config.GlobalDir(), root)
		seen = seen || st.FollowConnected
		if stop(st.FollowConnected) {
			return seen
		}
	}
}

type unimplementedChain struct {
	chainpb.UnimplementedChainServer
}

func TestFollowRecordsConnectedOnlyOnAServerAnswer(t *testing.T) {
	shortFollowTimings(t)
	const connectedLine = "connected: satelle.dev answered"
	t.Run("unreachable server", func(t *testing.T) {
		newMachine(t)
		f, out := followerHere(t, binding{Server: closedEndpoint(t), Project: "p"})
		if everConnected(t, f, func(bool) bool { return strings.Contains(out.String(), "backing off until") }) {
			t.Fatal("an unreachable server was recorded as connected")
		}
		if strings.Contains(out.String(), connectedLine) {
			t.Errorf("an unreachable server printed a connected line:\n%s", out.String())
		}
	})
	t.Run("unimplemented server", func(t *testing.T) {
		newMachine(t)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		g := grpc.NewServer()
		chainpb.RegisterChainServer(g, unimplementedChain{})
		go func() { _ = g.Serve(ln) }()
		t.Cleanup(g.Stop)
		f, out := followerHere(t, binding{Server: "http://" + ln.Addr().String(), Project: "p"})
		if everConnected(t, f, func(bool) bool { return strings.Contains(out.String(), "does not serve Chain.Subscribe") }) {
			t.Fatal("a server that does not serve Chain.Subscribe was recorded as connected")
		}
		if strings.Contains(out.String(), connectedLine) {
			t.Errorf("a server that does not serve Chain.Subscribe printed a connected line:\n%s", out.String())
		}
		if n := strings.Count(out.String(), "does not serve Chain.Subscribe"); n != 1 {
			t.Errorf("%d unimplemented line(s), want 1:\n%s", n, out.String())
		}
	})
	t.Run("rejecting server", func(t *testing.T) {
		srv := fakeserver.Start(t, testToken)
		newMachine(t)
		f, out := followerHere(t, binding{Server: srv.URL, Project: "no-such-project"})
		if everConnected(t, f, func(bool) bool { return strings.Contains(out.String(), "retrying in 2s") }) {
			t.Fatal("a server that rejects the subscription was recorded as connected")
		}
		if strings.Contains(out.String(), connectedLine) {
			t.Errorf("a server that rejects the subscription printed a connected line:\n%s", out.String())
		}
		if !inOrder(out.String(), "retrying in 250ms", "retrying in 500ms", "retrying in 1s", "retrying in 2s") {
			t.Errorf("the retry did not double from 250ms to 2s on a rejected stream:\n%s", out.String())
		}
	})
	t.Run("answering then unanswering server", func(t *testing.T) {
		steady := followSteady
		followSteady = 1500 * time.Millisecond
		t.Cleanup(func() { followSteady = steady })
		srv := fakeserver.Start(t, testToken)
		newMachine(t)
		must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
		f, out := followerHere(t, binding{})
		failing := false
		if !everConnected(t, f, func(c bool) bool {
			if !failing {
				if c && strings.Contains(out.String(), connectedLine) {
					srv.FailMethods("Heads")
					failing = true
				}
				return false
			}
			return !c && strings.Contains(out.String(), "liveness probe failed")
		}) {
			t.Fatalf("connected was never recorded:\n%s", out.String())
		}
		if !inOrder(out.String(), "subscribed to satelle.dev", connectedLine, "liveness probe failed") {
			t.Errorf("follow output is not subscribed, then connected, then probe failed:\n%s", out.String())
		}
	})
}

func TestTimerContractsNameFollowAsOwner(t *testing.T) {
	root := NewRootCmd()
	for _, path := range [][]string{
		{"ledger", "autosync"}, {"ledger", "follow"}, {"ledger"}, {"service"},
		{"service", "install"}, {"service", "refresh"}, {"doctor"}, {"project", "bind"},
	} {
		c, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("%v: %v", path, err)
		}
		text := c.Short + "\n" + c.Long
		if !strings.Contains(text, "satelle ledger follow") || !strings.Contains(text, "fallback") {
			t.Errorf("satelle %s --help does not name follow as the owner and the timer as the fallback", strings.Join(path, " "))
		}
	}
	for _, topic := range []string{"ledger-store", "queues", "projects"} {
		tp, ok := help.Get(topic)
		if !ok {
			t.Fatalf("no help topic %s", topic)
		}
		if body := tp.Body; !strings.Contains(body, "satelle ledger follow") || !strings.Contains(body, "fallback") {
			t.Errorf("satelle help %s does not name follow as the owner and the timer as the fallback", topic)
		}
	}
	if unit := renderSyncService("x"); !strings.Contains(unit, "fallback") || !strings.Contains(unit, "satelle ledger follow") {
		t.Errorf("the sync unit's Description:\n%s", unit)
	}
}

func TestDoctorNotesASkippedTimerPass(t *testing.T) {
	newMachine(t)
	_, root := thisRepoRoot(t)
	now := time.Now()
	if err := syncstate.RecordPass(config.GlobalDir(), root, syncstate.Pass{Store: "satelle.dev project p", Pushed: 2, Pulled: 1}, now); err != nil {
		t.Fatal(err)
	}
	if err := syncstate.RecordTimerPass(config.GlobalDir(), root, followSkipReason, now); err != nil {
		t.Fatal(err)
	}
	in, err := loadDoctorInput("")
	if err != nil {
		t.Fatal(err)
	}
	_, notes := checkSync(context.Background(), in)
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "last timer pass") || !strings.Contains(joined, "skipped: satelle ledger follow is connected") || strings.Contains(joined, "pushed") {
		t.Errorf("notes for a skipped timer pass:\n%s", joined)
	}
	if err := syncstate.RecordTimerPass(config.GlobalDir(), root, "", now); err != nil {
		t.Fatal(err)
	}
	_, notes = checkSync(context.Background(), in)
	if joined := strings.Join(notes, "\n"); !strings.Contains(joined, "pushed 2 item(s), pulled 1 item(s)") {
		t.Errorf("notes after a full timer pass:\n%s", joined)
	}
}
