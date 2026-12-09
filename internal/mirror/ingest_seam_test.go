package mirror

import (
	"bytes"
	"context"
	"database/sql"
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

func seamServer(t *testing.T, s *Store, apply func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error) (*httptest.Server, func() []string) {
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
	srv, lines := seamServer(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
		time.Sleep(slowIngest + 100*time.Millisecond)
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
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
	srv, lines := seamServer(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
		if applies.Add(1) == 1 {
			time.Sleep(slowIngest + 100*time.Millisecond)
		}
		if failApply.Load() {
			return errors.New("apply refused")
		}
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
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
	if len(got) != 1 {
		t.Fatalf("want one failure line, got %q", got)
	}
	for _, want := range []string{"ingest snapshot rk-seam:", "project=seam", "err=apply refused", "replaced=false"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("failure line missing %q: %s", want, got[0])
		}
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
	srv, lines := seamServer(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
		applyCalls.Add(1)
		once.Do(func() { close(started) })
		time.Sleep(slowIngest + 200*time.Millisecond)
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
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

func peerSnapshot(t *testing.T, h http.Handler, from string, snap Snapshot) int {
	t.Helper()
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/ingest/snapshot", bytes.NewReader(body))
	req.RemoteAddr = from
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func flagBoard(t *testing.T, s *Store, key string) (flag int, board, identity string) {
	t.Helper()
	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRow(`SELECT pushed_loopback FROM partitions WHERE repo_key = ?`, key).Scan(&flag); err != nil {
		t.Fatal(err)
	}
	_ = tx.QueryRow(`SELECT payload FROM items WHERE repo_key = ? AND kind = ? AND id = ?`, key, KindBoard, BoardRowID).Scan(&board)
	_ = tx.QueryRow(`SELECT payload FROM items WHERE repo_key = ? AND kind = 'identity' AND id = 'meta'`, key).Scan(&identity)
	return flag, board, identity
}

func seamBoardSnap(key, column, project string) Snapshot {
	board, _ := json.Marshal(Board{Columns: []BoardColumn{{Name: column, Stories: []string{"sty_1"}}}})
	ident, _ := json.Marshal(IdentityMeta{ProjectName: column, Hosted: &HostedMeta{Server: "https://satelle.dev", Project: project}})
	return Snapshot{
		RepoKey: key, Slug: key,
		Stories:  []json.RawMessage{json.RawMessage(`{"id":"sty_1","title":"` + column + `"}`)},
		Identity: ident, Board: board,
	}
}

func TestPushLoopbackSetInSameTransaction(t *testing.T) {
	const key = "rk-tx"
	const local, remote = "127.0.0.1:5", "192.0.2.1:5"
	loopbackBoard := func(s *Store) (Board, bool) {
		b, _, ok, err := s.LoopbackBoard(context.Background(), "https://satelle.dev", []string{"prj_1"})
		if err != nil {
			t.Fatal(err)
		}
		return b, ok
	}
	setup := func(t *testing.T) (*Store, http.Handler, *atomic.Bool) {
		s := openStore(t)
		var cancelApply atomic.Bool
		h := &IngestHandler{Store: s, apply: func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
			if cancelApply.Load() {
				cctx, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cctx
			}
			return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
		}}
		mux := http.NewServeMux()
		h.Mount(mux)
		return s, mux, &cancelApply
	}
	for _, tc := range []struct {
		name   string
		remote func(cancelApply *atomic.Bool) Snapshot
	}{
		{"context cancelled before commit", func(cancelApply *atomic.Bool) Snapshot {
			cancelApply.Store(true)
			return seamBoardSnap(key, "remote", "prj_1")
		}},
		{"collision on duplicate story ids", func(*atomic.Bool) Snapshot {
			snap := seamBoardSnap(key, "remote", "prj_1")
			snap.Stories = append(snap.Stories, json.RawMessage(`{"id":"sty_1","title":"dup"}`))
			return snap
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, h, cancelApply := setup(t)
			if code := peerSnapshot(t, h, local, seamBoardSnap(key, "local", "prj_1")); code != http.StatusOK {
				t.Fatalf("loopback snapshot: %d", code)
			}
			flag, board, identity := flagBoard(t, s, key)
			if flag != 1 {
				t.Fatalf("after a loopback full snapshot pushed_loopback = %d", flag)
			}
			if code := peerSnapshot(t, h, remote, tc.remote(cancelApply)); code == http.StatusOK {
				t.Fatal("the remote snapshot's apply was meant to fail")
			}
			cancelApply.Store(false)
			flag2, board2, identity2 := flagBoard(t, s, key)
			if board2 != board || identity2 != identity {
				t.Fatalf("a failed remote apply changed the rows: board %q -> %q, identity %q -> %q", board, board2, identity, identity2)
			}
			if flag2 != 0 {
				t.Fatalf("after a failed remote apply pushed_loopback = %d, want 0 (cleared by its TouchPush)", flag2)
			}
			if _, ok := loopbackBoard(s); ok {
				t.Fatal("LoopbackBoard after a remote write: ok=true")
			}
			if code := peerSnapshot(t, h, local, seamBoardSnap(key, "local-again", "prj_1")); code != http.StatusOK {
				t.Fatalf("loopback snapshot: %d", code)
			}
			if flag, _, _ := flagBoard(t, s, key); flag != 1 {
				t.Fatalf("a later loopback full snapshot left pushed_loopback = %d", flag)
			}
			if b, ok := loopbackBoard(s); !ok || b.Columns[0].Name != "local-again" {
				t.Fatalf("LoopbackBoard = %+v ok=%v, want local-again", b, ok)
			}
		})
	}
	t.Run("failed loopback apply keeps a cleared flag", func(t *testing.T) {
		s, h, cancelApply := setup(t)
		if code := peerSnapshot(t, h, local, seamBoardSnap(key, "local", "prj_1")); code != http.StatusOK {
			t.Fatalf("loopback snapshot: %d", code)
		}
		if code := peerSnapshot(t, h, remote, seamBoardSnap(key, "remote", "prj_1")); code != http.StatusOK {
			t.Fatalf("remote snapshot: %d", code)
		}
		_, board, _ := flagBoard(t, s, key)
		cancelApply.Store(true)
		if code := peerSnapshot(t, h, local, seamBoardSnap(key, "local-2", "prj_1")); code == http.StatusOK {
			t.Fatal("the loopback apply was meant to fail")
		}
		flag, board2, _ := flagBoard(t, s, key)
		if flag != 0 || board2 != board || !strings.Contains(board2, "remote") {
			t.Fatalf("after a failed loopback apply: flag=%d board=%q, want 0 and the remote board", flag, board2)
		}
		if _, ok := loopbackBoard(s); ok {
			t.Fatal("LoopbackBoard over the remote rows: ok=true")
		}
	})
}

func TestPushLoopbackMatchesStoredRowsUnderRace(t *testing.T) {
	const key = "rk-race"
	s := openStore(t)
	mux := http.NewServeMux()
	(&IngestHandler{Store: s}).Mount(mux)
	done := make(chan struct{})
	var bad atomic.Value
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			b, _, ok, err := s.LoopbackBoard(context.Background(), "https://satelle.dev", []string{"prj_1"})
			if err == nil && ok && strings.HasPrefix(b.Columns[0].Name, "remote-") {
				bad.Store(b.Columns[0].Name)
			}
		}
	}()
	var writers sync.WaitGroup
	var ok200 atomic.Int32
	for i := range 50 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			from, column := "127.0.0.1:5", fmt.Sprintf("local-%d", i)
			if i%2 == 1 {
				from, column = "192.0.2.1:5", fmt.Sprintf("remote-%d", i)
			}
			if peerSnapshot(t, mux, from, seamBoardSnap(key, column, "prj_1")) == http.StatusOK {
				ok200.Add(1)
			}
		}()
	}
	writers.Wait()
	close(done)
	readers.Wait()
	if v := bad.Load(); v != nil {
		t.Fatalf("LoopbackBoard returned a remote board: %v", v)
	}
	if ok200.Load() == 0 {
		t.Fatal("no snapshot applied")
	}
	flag, board, _ := flagBoard(t, s, key)
	if flag == 1 && !strings.Contains(board, `"local-`) {
		t.Fatalf("pushed_loopback=1 over board %s", board)
	}
	if strings.Contains(board, `"remote-`) && flag != 0 {
		t.Fatalf("a remote board %s stored with pushed_loopback=%d", board, flag)
	}
}

func TestFailedApplyReplacedByNewerPush(t *testing.T) {
	s := openStore(t)
	release := make(chan struct{})
	started := make(chan struct{})
	var applies atomic.Int32
	q := newQueueHarness(t, s, func(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
		if applies.Add(1) == 1 {
			close(started)
			<-release
			return errors.New("apply refused")
		}
		return s.ApplySnapshot(ctx, repoKey, replace, merge, now, loopback)
	})
	first, _ := q.pushAsync(t, seamSnap)
	<-started
	newer := seamSnap
	newer.Stories = []json.RawMessage{json.RawMessage(`{"id":"sty_1","status":"done"}`)}
	second, _ := q.pushAsync(t, newer)
	close(release)
	if r := <-first; r.code != http.StatusInternalServerError {
		t.Errorf("failed push: %d, want 500", r.code)
	}
	if r := <-second; r.code != http.StatusOK {
		t.Errorf("newer push: %d, want 200", r.code)
	}
	q.waitIdle(t)
	var failed []string
	for _, l := range q.logged() {
		if strings.Contains(l, "err=") {
			failed = append(failed, l)
		}
	}
	if len(failed) != 1 || !strings.Contains(failed[0], "ingest snapshot rk-seam: project=seam") || !strings.Contains(failed[0], "err=apply refused replaced=true") {
		t.Fatalf("want one failure line replaced by the newer push, got %q", failed)
	}
	if h, err := s.SnapshotHash(context.Background(), "rk-seam"); err != nil || h != StateDigest(newer) {
		t.Errorf("snapshot hash %q (%v), want the newer push's digest", h, err)
	}
}

func TestDecodeFailureLogsProject(t *testing.T) {
	s := openStore(t)
	srv, lines := seamServer(t, s, nil)
	resp, err := http.Post(srv.URL+"/ingest/snapshot", "application/json", strings.NewReader("{not json"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad json status %d", resp.StatusCode)
	}
	got := lines()
	if len(got) != 1 || !strings.Contains(got[0], "ingest snapshot ") || !strings.Contains(got[0], "err=bad json replaced=false") {
		t.Fatalf("want one bad json line, got %q", got)
	}
}
