//go:build integration

package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const pushClientTimeout = 3 * time.Second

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
	lines := q.logged()[mark:]
	t.Logf("one-event push: %q", lines)
	if len(lines) != 1 {
		t.Fatalf("want one line for the one-event push, got %q", lines)
	}
	if apply, ok := lineDuration(lines[0], "apply="); !ok || apply >= time.Second {
		t.Errorf("a one-event push on a %d MB project applied in %s, want under 1s: %s", len(seed)>>20, apply, lines[0])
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
	mark = len(q.logged())
	impatient := &http.Client{Timeout: pushClientTimeout}
	var wg sync.WaitGroup
	for _, body := range bodies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if resp, err := impatient.Post(q.srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body)); err == nil {
				resp.Body.Close()
			}
		}()
		<-q.enqueued
	}
	wg.Wait()
	q.waitIdle(t)
	burst := q.logged()[mark:]
	t.Logf("burst: %q", burst)
	coalesced := false
	for _, l := range burst {
		for _, bad := range []string{"err=", "SQLITE_BUSY", "database is locked", "context canceled"} {
			if strings.Contains(l, bad) {
				t.Errorf("burst push logged %q: %s", bad, l)
			}
		}
		coalesced = coalesced || !strings.Contains(l, " coalesced=0")
	}
	if !coalesced {
		t.Errorf("no push of the burst was coalesced: %q", burst)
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
