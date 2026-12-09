package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type queueHarness struct {
	h        *IngestHandler
	srv      *httptest.Server
	mu       sync.Mutex
	lines    []string
	enqueued chan *applyJob
}

func newQueueHarness(t *testing.T, s *Store, apply func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error) *queueHarness {
	t.Helper()
	q := &queueHarness{enqueued: make(chan *applyJob, 256)}
	q.h = &IngestHandler{Store: s, apply: apply, onEnqueue: func(j *applyJob) { q.enqueued <- j }}
	q.h.Log = func(format string, args ...any) {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.lines = append(q.lines, fmt.Sprintf(format, args...))
	}
	mux := http.NewServeMux()
	q.h.Mount(mux)
	q.srv = httptest.NewServer(mux)
	t.Cleanup(q.srv.Close)
	t.Cleanup(func() { q.waitIdle(t) })
	return q
}

func (q *queueHarness) logged() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string(nil), q.lines...)
}

func (q *queueHarness) waitIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !q.h.idle() {
		if time.Now().After(deadline) {
			t.Fatal("the ingest queue never drained")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type pushResult struct {
	code int
	body map[string]any
}

func (q *queueHarness) pushAsync(t *testing.T, snap Snapshot) (<-chan pushResult, *applyJob) {
	t.Helper()
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan pushResult, 1)
	go func() {
		resp, err := http.Post(q.srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
		if err != nil {
			out <- pushResult{code: -1}
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out <- pushResult{code: resp.StatusCode, body: m}
	}()
	select {
	case j := <-q.enqueued:
		return out, j
	case <-time.After(10 * time.Second):
		t.Fatal("push was never queued")
	}
	return nil, nil
}

func storySnap(key string, stories ...string) Snapshot {
	snap := Snapshot{RepoKey: key, Slug: key}
	for _, id := range stories {
		snap.Stories = append(snap.Stories, json.RawMessage(`{"id":"`+id+`"}`))
	}
	return snap
}

func storyIDs(t *testing.T, s *Store, key string) []string {
	t.Helper()
	rows, err := s.ListItems(context.Background(), key, "story")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestOverlappingPushesCoalesce(t *testing.T) {
	s := openStore(t)
	release := make(chan struct{})
	started := make(chan struct{})
	var applies atomic.Int32
	q := newQueueHarness(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
		if applies.Add(1) == 1 {
			close(started)
			<-release
		}
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
	})
	const key = "rk-coalesce"
	p1, _ := q.pushAsync(t, storySnap(key, "sty_1"))
	<-started
	p2, _ := q.pushAsync(t, storySnap(key, "sty_1", "sty_2"))
	p3, _ := q.pushAsync(t, storySnap(key, "sty_1", "sty_2", "sty_3"))
	last := storySnap(key, "sty_1", "sty_2", "sty_3", "sty_4")
	p4, _ := q.pushAsync(t, last)
	close(release)

	for name, ch := range map[string]<-chan pushResult{"P2": p2, "P3": p3} {
		r := <-ch
		if r.code != http.StatusOK || r.body["superseded"] != true {
			t.Errorf("%s: %d %v, want 200 superseded", name, r.code, r.body)
		}
	}
	for name, ch := range map[string]<-chan pushResult{"P1": p1, "P4": p4} {
		r := <-ch
		if r.code != http.StatusOK || r.body["ok"] != true || r.body["superseded"] == true {
			t.Errorf("%s: %d %v, want 200 ok", name, r.code, r.body)
		}
	}
	q.waitIdle(t)
	if n := applies.Load(); n != 2 {
		t.Errorf("apply ran %d times, want 2 (P1 and P4)", n)
	}
	if h, err := s.SnapshotHash(context.Background(), key); err != nil || h != StateDigest(last) {
		t.Errorf("snapshot hash %q (%v), want the digest of P4", h, err)
	}
	if got := strings.Join(storyIDs(t, s, key), ","); got != "sty_1,sty_2,sty_3,sty_4" {
		t.Errorf("stories %s, want P4's", got)
	}
	var coalesced []string
	for _, l := range q.logged() {
		if strings.Contains(l, "err=") {
			t.Errorf("a coalesced push logged an error: %s", l)
		}
		if !strings.Contains(l, " coalesced=0") {
			coalesced = append(coalesced, l)
		}
	}
	if len(coalesced) != 1 || !strings.Contains(coalesced[0], "ingest snapshot "+key+": project="+key) || !strings.Contains(coalesced[0], " coalesced=2") || !strings.Contains(coalesced[0], "stories=4") {
		t.Errorf("want one line for P4 with coalesced=2, got %q", coalesced)
	}
}

func TestPartialNotDroppedByCoalescing(t *testing.T) {
	s := openStore(t)
	release := make(chan struct{})
	started := make(chan struct{})
	var applies atomic.Int32
	q := newQueueHarness(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
		if applies.Add(1) == 1 {
			close(started)
			<-release
		}
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
	})
	const key = "rk-partial"
	f1, _ := q.pushAsync(t, storySnap(key, "sty_1"))
	<-started
	f2, _ := q.pushAsync(t, storySnap(key, "sty_1", "sty_2"))
	d := storySnap(key, "sty_9")
	d.Kinds = []string{"story"}
	d.MergeKinds = []string{"story"}
	dr, _ := q.pushAsync(t, d)
	close(release)
	for name, ch := range map[string]<-chan pushResult{"F1": f1, "F2": f2, "D": dr} {
		if r := <-ch; r.code != http.StatusOK || r.body["superseded"] == true {
			t.Errorf("%s: %d %v, want an applied 200", name, r.code, r.body)
		}
	}
	q.waitIdle(t)
	if n := applies.Load(); n != 3 {
		t.Errorf("apply ran %d times, want 3", n)
	}
	if got := strings.Join(storyIDs(t, s, key), ","); got != "sty_1,sty_2,sty_9" {
		t.Errorf("stories %s, want F2's plus the merged sty_9", got)
	}
}

func TestPushesAcrossProjectsNeverBusy(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	q := newQueueHarness(t, s, nil)
	impatient := &http.Client{Timeout: 50 * time.Millisecond}
	var lastMu sync.Mutex
	last := map[string]uint64{}
	digests := map[uint64]string{}
	q.h.onEnqueue = func(j *applyJob) {
		lastMu.Lock()
		defer lastMu.Unlock()
		digests[j.seq] = j.prep.digest
		if j.seq > last[j.snap.RepoKey] {
			last[j.snap.RepoKey] = j.seq
		}
	}
	var wg sync.WaitGroup
	for p := range 4 {
		key := "rk-busy-" + strconv.Itoa(p)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 5 {
				snap := storySnap(key, "sty_"+strconv.Itoa(i))
				for e := range 400 {
					snap.LedgerEvents = append(snap.LedgerEvents, json.RawMessage(`{"id":"evt_`+strconv.Itoa(i)+`_`+strconv.Itoa(e)+`","body":"`+strings.Repeat("x", 200)+`"}`))
				}
				body, _ := json.Marshal(snap)
				if resp, err := impatient.Post(q.srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body)); err == nil {
					resp.Body.Close()
				}
				ev, _ := json.Marshal(ChangeEvent{RepoKey: key, Topic: "stories"})
				if resp, err := http.Post(q.srv.URL+"/ingest/change", "application/json", bytes.NewReader(ev)); err == nil {
					resp.Body.Close()
				}
				cf, _ := json.Marshal(ConfirmEvent{RepoKey: key, Digest: "nope"})
				if resp, err := http.Post(q.srv.URL+"/ingest/confirm", "application/json", bytes.NewReader(cf)); err == nil {
					resp.Body.Close()
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 20 {
			if err := s.ApplyChain(ctx, ReadModelKey("https://satelle.dev", "prj_1"), "sty_x", "story", ItemRow{ID: "sty_x", Payload: `{"n":` + strconv.Itoa(i) + `}`}, nil, nil, time.Now()); err != nil {
				t.Errorf("read-model write: %v", err)
			}
		}
	}()
	wg.Wait()
	q.waitIdle(t)
	for _, l := range q.logged() {
		for _, bad := range []string{"database is locked", "SQLITE_BUSY", "context canceled", "err="} {
			if strings.Contains(l, bad) {
				t.Errorf("ingest logged %q: %s", bad, l)
			}
		}
	}
	lastMu.Lock()
	defer lastMu.Unlock()
	for p := range 4 {
		key := "rk-busy-" + strconv.Itoa(p)
		if h, err := s.SnapshotHash(ctx, key); err != nil || h != digests[last[key]] {
			t.Errorf("%s: snapshot hash %q (%v), want the digest of its last queued push", key, h, err)
		}
	}
}

func TestApplyStatsCountOnlyChangedRows(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	const key = "rk-stats"
	snap := storySnap(key, "sty_1", "sty_2")
	for e := range 50 {
		snap.LedgerEvents = append(snap.LedgerEvents, json.RawMessage(`{"id":"evt_`+strconv.Itoa(e)+`"}`))
	}
	apply := func(snap Snapshot) applyStats {
		t.Helper()
		if _, err := s.TouchPush(ctx, key, key, time.Now(), false); err != nil {
			t.Fatal(err)
		}
		st, err := s.applyPrepared(ctx, key, prepareSnapshot(snap), time.Now(), false)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	apply(snap)
	snap.LedgerEvents = append(snap.LedgerEvents, json.RawMessage(`{"id":"evt_new"}`))
	if st := apply(snap); st.rowsWritten != 1 || st.rowsDeleted != 0 || st.kindsSkipped == 0 {
		t.Errorf("one added event: %+v, want 1 written and the other kinds skipped", st)
	}
	snap.Stories = snap.Stories[1:]
	if st := apply(snap); st.rowsWritten != 0 || st.rowsDeleted != 1 {
		t.Errorf("one removed story: %+v, want 1 deleted", st)
	}
	if h, _ := s.SnapshotHash(ctx, key); h != StateDigest(snap) {
		t.Errorf("snapshot hash %q, want %q", h, StateDigest(snap))
	}
}
