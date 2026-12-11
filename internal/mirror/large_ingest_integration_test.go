//go:build integration

package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const heldApply = 3*time.Second + 500*time.Millisecond

type largeProject struct {
	key     string
	events  int
	stories int
	version int
}

func (p largeProject) snapshot() Snapshot {
	snap := Snapshot{RepoKey: p.key, Slug: p.key}
	body := strings.Repeat("b", 1150)
	for i := range p.events {
		snap.LedgerEvents = append(snap.LedgerEvents, json.RawMessage(fmt.Sprintf(`{"id":"evt_%06d","item":"sty_%04d","kind":"note","v":%d,"body":"%s"}`, i, i%p.stories, p.version, body)))
	}
	doc := strings.Repeat("d", 480)
	for i := range p.stories {
		snap.Stories = append(snap.Stories, json.RawMessage(fmt.Sprintf(`{"id":"sty_%04d","title":"story %d","status":"plan"}`, i, i)))
		snap.StoryDocs = append(snap.StoryDocs, json.RawMessage(fmt.Sprintf(`{"id":"sty_%04d/plan","v":%d,"body":"%s"}`, i, p.version, doc)))
	}
	return snap
}

func marshalSnap(t *testing.T, snap Snapshot) []byte {
	t.Helper()
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLargeProjectPushesCoalesceWithoutBusy(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	q := newQueueHarness(t, s, nil)
	prevSlow := slowIngest
	slowIngest = 0
	t.Cleanup(func() { slowIngest = prevSlow })
	var lastMu sync.Mutex
	var lastDigest string
	q.h.onEnqueue = func(j *applyJob) {
		lastMu.Lock()
		lastDigest = j.prep.digest
		lastMu.Unlock()
		q.enqueued <- j
	}

	p := largeProject{key: "rk-large", events: 77000, stories: 3400}
	seed := marshalSnap(t, p.snapshot())
	if len(seed) < 90<<20 {
		t.Fatalf("synthetic snapshot is %d bytes, want at least 90 MB", len(seed))
	}
	resp, err := http.Post(q.srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(seed))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	<-q.enqueued
	q.waitIdle(t)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed status %d", resp.StatusCode)
	}

	one := p.snapshot()
	one.LedgerEvents = append(one.LedgerEvents, json.RawMessage(`{"id":"evt_extra_0","kind":"note"}`))
	one.StoryDocs[42] = json.RawMessage(`{"id":"sty_0042/plan","v":1,"body":"changed"}`)
	mark := len(q.logged())
	resp, err = http.Post(q.srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(marshalSnap(t, one)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	<-q.enqueued
	q.waitIdle(t)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("one-event push status %d", resp.StatusCode)
	}
	lines := q.logged()[mark:]
	t.Logf("one-event push: %q", lines)
	if len(lines) != 1 {
		t.Fatalf("want one line for the one-event push, got %q", lines)
	}
	if !strings.Contains(lines[0], " rows_written=2 ") {
		t.Errorf("a one-event, one-doc push must write two rows: %s", lines[0])
	}

	bumped := p
	bumped.version = 1
	bodies := make([][]byte, 3)
	var newest Snapshot
	for i := range bodies {
		snap := bumped.snapshot()
		for e := range i + 1 {
			snap.LedgerEvents = append(snap.LedgerEvents, json.RawMessage(`{"id":"evt_burst_`+strconv.Itoa(e)+`","kind":"note"}`))
		}
		bodies[i] = marshalSnap(t, snap)
		newest = snap
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var held atomic.Int32
	q.h.apply = func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
		if held.Add(1) == 1 {
			close(started)
			<-release
		}
		time.Sleep(heldApply)
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
	}

	mark = len(q.logged())
	results := make([]pushResult, len(bodies))
	var wg sync.WaitGroup
	post := func(i int) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(q.srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(bodies[i]))
			if err != nil {
				results[i] = pushResult{code: -1, body: map[string]any{"error": err.Error()}}
				return
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			var m map[string]any
			if json.Unmarshal(raw, &m) != nil {
				m = map[string]any{"raw": string(raw)}
			}
			results[i] = pushResult{code: resp.StatusCode, body: m}
		}()
		<-q.enqueued
	}
	post(0)
	<-started
	post(1)
	post(2)
	close(release)
	wg.Wait()
	q.waitIdle(t)

	for i, r := range results {
		if r.code != http.StatusOK {
			t.Errorf("burst push %d answered %d, want 200 (a busy store answers 500): %v", i+1, r.code, r.body)
			continue
		}
		if r.body["ok"] != true {
			t.Errorf("burst push %d answered %v, want ok", i+1, r.body)
		}
		if superseded := r.body["superseded"] == true; superseded != (i == 1) {
			t.Errorf("burst push %d superseded=%t, want only push 2 superseded: %v", i+1, superseded, r.body)
		}
	}
	burst := q.logged()[mark:]
	t.Logf("burst: %q", burst)
	for _, l := range burst {
		for _, bad := range []string{"err=", "SQLITE_BUSY", "database is locked", "context canceled"} {
			if strings.Contains(l, bad) {
				t.Errorf("burst push logged %q: %s", bad, l)
			}
		}
	}
	if len(burst) != 2 {
		t.Fatalf("want a line for each applied push of the burst (pushes 1 and 3), got %q", burst)
	}
	var first, newestLine int
	for _, l := range burst {
		switch {
		case strings.Contains(l, " ledger=77001 ") && strings.Contains(l, " coalesced=0"):
			first++
		case strings.Contains(l, " ledger=77003 ") && strings.Contains(l, " coalesced=1"):
			newestLine++
		}
	}
	if first != 1 || newestLine != 1 {
		t.Errorf("want push 1 applied with coalesced=0 and push 3 applied with coalesced=1, got %q", burst)
	}
	if n := held.Load(); n != 2 {
		t.Errorf("%d burst applies went through the hold, want 2", n)
	}
	lastMu.Lock()
	want := lastDigest
	lastMu.Unlock()
	if want != StateDigest(newest) {
		t.Fatalf("the last queued push is not the newest snapshot")
	}
	if h, err := s.SnapshotHash(ctx, p.key); err != nil || h != want {
		t.Errorf("snapshot hash %q (%v), want the newest push's digest", h, err)
	}
	if _, err := s.GetItem(ctx, p.key, "ledger_event", "evt_burst_2"); err != nil {
		t.Errorf("the newest push's event row is missing: %v", err)
	}
}
