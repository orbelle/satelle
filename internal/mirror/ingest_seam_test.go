package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func seamServer(t *testing.T, s *Store, apply func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time) error) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	h := &IngestHandler{Store: s, apply: apply, Log: func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}}
	mux := http.NewServeMux()
	h.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

func postSnapshotStatus(t *testing.T, base string, snap Snapshot) int {
	t.Helper()
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/ingest/snapshot", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

var seamSnap = Snapshot{
	RepoKey: "rk-seam", Slug: "seam",
	Stories:      []json.RawMessage{json.RawMessage(`{"id":"sty_1","status":"plan"}`), json.RawMessage(`{"id":"sty_2","status":"done"}`)},
	LedgerEvents: []json.RawMessage{json.RawMessage(`{"id":"evt_1"}`)},
	Docs:         []json.RawMessage{json.RawMessage(`{"path":"a.md"}`)},
}

func TestSlowIngestLogsPhases(t *testing.T) {
	s := openStore(t)
	srv, lines := seamServer(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time) error {
		time.Sleep(slowIngest + 100*time.Millisecond)
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now)
	})
	if code := postSnapshotStatus(t, srv.URL, seamSnap); code != http.StatusOK {
		t.Fatalf("slow ingest status %d", code)
	}
	got := lines()
	if len(got) != 1 {
		t.Fatalf("want one ingest line, got %q", got)
	}
	line := got[0]
	for _, want := range []string{"ingest snapshot rk-seam:", "bytes=", "stories=2", "ledger=1", "docs=1", "read=", "apply=", "on_ingest=", "total="} {
		if !strings.Contains(line, want) {
			t.Errorf("ingest line missing %q: %s", want, line)
		}
	}
	if strings.Contains(line, "err=") {
		t.Errorf("a successful slow ingest carries no err: %s", line)
	}
	if apply, ok := lineDuration(line, "apply="); !ok || apply < slowIngest {
		t.Errorf("apply= must read at least %s, whatever the node's load: %s", slowIngest, line)
	}
}

func lineDuration(line, key string) (time.Duration, bool) {
	for _, f := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(f, key); ok {
			d, err := time.ParseDuration(v)
			return d, err == nil
		}
	}
	return 0, false
}

func TestFailedIngestLogsAndKeepsFreshness(t *testing.T) {
	s := openStore(t)
	var failApply atomic.Bool
	var applies atomic.Int32
	srv, lines := seamServer(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time) error {
		if applies.Add(1) == 1 {
			time.Sleep(slowIngest + 100*time.Millisecond)
		}
		if failApply.Load() {
			return errors.New("apply refused")
		}
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now)
	})
	if code := postSnapshotStatus(t, srv.URL, seamSnap); code != http.StatusOK {
		t.Fatalf("seed ingest status %d", code)
	}
	seed := lines()
	if len(seed) != 1 || !strings.Contains(seed[0], "ingest snapshot rk-seam:") || strings.Contains(seed[0], "err=") {
		t.Fatalf("want one slow seed line without err=, got %q", seed)
	}
	if apply, ok := lineDuration(seed[0], "apply="); !ok || apply < slowIngest {
		t.Fatalf("the held seed apply must read at least %s: %s", slowIngest, seed[0])
	}
	before, ok := partitionOf(t, s, "rk-seam").LastIngest()
	if !ok {
		t.Fatal("a committed snapshot must record its ingest time")
	}

	failApply.Store(true)
	time.Sleep(2 * time.Millisecond)
	changed := seamSnap
	changed.Stories = []json.RawMessage{json.RawMessage(`{"id":"sty_1","status":"in_progress"}`)}
	if code := postSnapshotStatus(t, srv.URL, changed); code != http.StatusInternalServerError {
		t.Fatalf("failed apply status %d, want 500", code)
	}
	after, _ := partitionOf(t, s, "rk-seam").LastIngest()
	if !after.Equal(before) {
		t.Errorf("LastIngest moved on a failed apply: %s -> %s", before, after)
	}
	got := lines()[len(seed):]
	if len(got) != 1 || !strings.Contains(got[0], "ingest snapshot rk-seam:") || !strings.Contains(got[0], "err=apply refused") {
		t.Fatalf("want one failure line with err=, got %q", got)
	}

	failApply.Store(false)
	time.Sleep(2 * time.Millisecond)
	if code := postSnapshotStatus(t, srv.URL, changed); code != http.StatusOK {
		t.Fatalf("recovering ingest status %d", code)
	}
	if fresh, _ := partitionOf(t, s, "rk-seam").LastIngest(); !fresh.After(before) {
		t.Errorf("LastIngest must move on a committed apply: %s -> %s", before, fresh)
	}
}

func TestSnapshotApplyOutlivesClient(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	var applyCalls atomic.Int32
	started := make(chan struct{})
	var once sync.Once
	srv, lines := seamServer(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time) error {
		applyCalls.Add(1)
		once.Do(func() { close(started) })
		time.Sleep(slowIngest + 200*time.Millisecond)
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now)
	})
	body, err := json.Marshal(seamSnap)
	if err != nil {
		t.Fatal(err)
	}
	digest := StateDigest(seamSnap)
	reqCtx, cancelReq := context.WithCancel(ctx)
	defer cancelReq()
	go func() {
		<-started
		cancelReq()
	}()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.URL+"/ingest/snapshot", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("the client was meant to stop waiting before the apply finished")
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(lines()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the apply never finished after the client stopped waiting")
		}
		time.Sleep(20 * time.Millisecond)
	}
	got := lines()
	if len(got) != 1 || !strings.Contains(got[0], "ingest snapshot rk-seam:") {
		t.Fatalf("want one ingest line, got %q", got)
	}
	if strings.Contains(got[0], "err=") {
		t.Errorf("an apply the client stopped waiting for logged an error: %s", got[0])
	}
	if hash, err := s.SnapshotHash(ctx, "rk-seam"); err != nil || hash != digest {
		t.Errorf("snapshot hash %q (%v), want %q", hash, err, digest)
	}
	p := partitionOf(t, s, "rk-seam")
	if _, ok := p.LastIngest(); !ok || p.Stale(time.Now()) {
		t.Errorf("the applied project is not marked fresh: %+v", p)
	}
	if n := applyCalls.Load(); n != 1 {
		t.Errorf("apply ran %d times, want 1", n)
	}
	if rows, err := s.ListItems(ctx, "rk-seam", "story"); err != nil || len(rows) != 2 {
		t.Errorf("story rows %v (%v), want 2", rows, err)
	}

	if err := s.MarkFresh(ctx, "rk-seam", time.Now().Add(-StaleAfter-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if code, out := postConfirm(t, srv.URL, ConfirmEvent{RepoKey: "rk-seam", Digest: digest}); code != http.StatusOK || out["fresh"] != true {
		t.Fatalf("confirm with the applied digest: %d %v, want fresh", code, out)
	}
	if partitionOf(t, s, "rk-seam").Stale(time.Now()) {
		t.Error("a matching confirm did not mark the project fresh")
	}

	calls, seq := applyCalls.Load(), partitionOf(t, s, "rk-seam").Seq
	for i := range 10 {
		if code, out := postConfirm(t, srv.URL, ConfirmEvent{RepoKey: "rk-seam", Digest: digest}); code != http.StatusOK || out["fresh"] != true {
			t.Fatalf("idle confirm %d: %d %v, want fresh", i, code, out)
		}
	}
	if n := applyCalls.Load(); n != calls {
		t.Errorf("ten idle confirms ran %d applies", n-calls)
	}
	if after := partitionOf(t, s, "rk-seam").Seq; after != seq {
		t.Errorf("ten idle confirms moved seq %d -> %d", seq, after)
	}
}
