package mirror_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/mirror"
)

func TestIngestMergeOnlyNeedsSeededPartition(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	mux := http.NewServeMux()
	(&mirror.IngestHandler{Store: s}).Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	post := func(path string, v any) (int, string) {
		t.Helper()
		body, _ := json.Marshal(v)
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, _ := post("/ingest/change", mirror.ChangeEvent{RepoKey: "rk-new", Topic: "stories"}); code != 200 {
		t.Fatalf("change event: %d", code)
	}
	delta := mirror.Snapshot{
		RepoKey:    "rk-new",
		Kinds:      []string{"seat", "identity"},
		MergeKinds: []string{"story", "task", "execution", "wave", "ledger_event"},
		Stories:    []json.RawMessage{[]byte(`{"id":"sty_edit","title":"Edited"}`)},
	}
	code, body := post("/ingest/snapshot", delta)
	if code != http.StatusConflict || !strings.HasPrefix(body, mirror.CodePartitionUnknown) {
		t.Fatalf("delta to an unseeded partition: %d %q, want 409 %s", code, body, mirror.CodePartitionUnknown)
	}
	if n, _ := s.CountItems(t.Context(), "rk-new", "story"); n != 0 {
		t.Fatalf("a refused delta wrote %d story row(s)", n)
	}

	full := mirror.Snapshot{RepoKey: "rk-new", Stories: []json.RawMessage{
		[]byte(`{"id":"sty_edit","title":"Old"}`), []byte(`{"id":"sty_other","title":"Other"}`),
	}}
	if code, body := post("/ingest/snapshot", full); code != 200 {
		t.Fatalf("full body: %d %s", code, body)
	}
	if code, body := post("/ingest/snapshot", delta); code != 200 {
		t.Fatalf("delta after a full body: %d %s", code, body)
	}
	stories, _ := s.ListItems(t.Context(), "rk-new", "story")
	if len(stories) != 2 || !strings.Contains(stories[0].Payload, "Edited") {
		t.Fatalf("delta must upsert its row and keep the rest: %v", stories)
	}
}

func TestIngestRemove(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h := &mirror.IngestHandler{Store: s}
	mux := http.NewServeMux()
	h.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	body, _ := json.Marshal(mirror.Snapshot{
		RepoKey: "rk-rm",
		Slug:    "rm",
		Stories: []json.RawMessage{[]byte(`{"id":"sty_x","title":"X"}`)},
	})
	resp, err := http.Post(srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("snapshot %d", resp.StatusCode)
	}

	rmBody, _ := json.Marshal(mirror.RemoveEvent{RepoKey: "rk-rm"})
	resp, err = http.Post(srv.URL+"/ingest/remove", "application/json", bytes.NewReader(rmBody))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("remove %d", resp.StatusCode)
	}
	parts, err := s.ListPartitions(t.Context())
	if err != nil || len(parts) != 0 {
		t.Fatalf("parts=%v err=%v", parts, err)
	}
	resp, err = http.Post(srv.URL+"/ingest/remove", "application/json", bytes.NewReader(rmBody))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("idempotent remove %d", resp.StatusCode)
	}
	resp, err = http.Post(srv.URL+"/ingest/remove", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty key status %d", resp.StatusCode)
	}
}

func TestIngestChangeAndSnapshot(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	var doorbells []string
	h := &mirror.IngestHandler{Store: s, OnChange: func(topic string) { doorbells = append(doorbells, topic) }}
	mux := http.NewServeMux()
	h.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	body, _ := json.Marshal(mirror.ChangeEvent{RepoKey: "rk1", Topic: "stories", Entity: "story", At: "t"})
	resp, err := http.Post(srv.URL+"/ingest/change", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("change status %d", resp.StatusCode)
	}

	snap := mirror.Snapshot{
		RepoKey:      "rk1",
		Slug:         "demo",
		Stories:      []json.RawMessage{[]byte(`{"id":"sty_a","title":"Hello"}`)},
		Tasks:        []json.RawMessage{[]byte(`{"id":"tsk_a","title":"Task"}`)},
		Docs:         []json.RawMessage{[]byte(`{"name":"wf","kind":"workflows","body":"x","mod_time":"2026-01-01T00:00:00Z","provenance":"authored","source":"/x"}`)},
		LedgerEvents: []json.RawMessage{[]byte(`{"id":"evt_1","story_id":"sty_a","kind":"status_transition"}`)},
		Seats:        []json.RawMessage{[]byte(`{"id":"sty_a","in_flight":true,"stale":false}`)},
		Identity:     json.RawMessage(`{"project_name":"demo","repo_root":"/tmp/demo","footer_email":"op@example.com"}`),
		Settings:     json.RawMessage(`{"repo_root":"/tmp/demo","rows":[]}`),
	}
	body, _ = json.Marshal(snap)
	resp, err = http.Post(srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("snapshot status %d", resp.StatusCode)
	}

	stories, err := s.ListItems(t.Context(), "rk1", "story")
	if err != nil || len(stories) != 1 {
		t.Fatalf("stories=%v err=%v", stories, err)
	}
	if !bytes.Contains([]byte(stories[0].Payload), []byte("Hello")) {
		t.Errorf("payload %s", stories[0].Payload)
	}
	for _, kind := range []string{"doc", "ledger_event", "seat", "identity", "settings"} {
		items, err := s.ListItems(t.Context(), "rk1", kind)
		if err != nil || len(items) == 0 {
			t.Errorf("kind %s: items=%v err=%v", kind, items, err)
		}
	}
	idPayload, err := s.GetItem(t.Context(), "rk1", "identity", "meta")
	if err != nil || !bytes.Contains([]byte(idPayload), []byte("op@example.com")) {
		t.Errorf("identity meta: %q err=%v", idPayload, err)
	}
	counts := map[string]int{}
	for _, kind := range []string{"story", "task", "doc", "ledger_event", "seat", "identity", "settings"} {
		items, err := s.ListItems(t.Context(), "rk1", kind)
		if err != nil {
			t.Fatal(err)
		}
		counts[kind] = len(items)
	}
	docs, _ := s.ListItems(t.Context(), "rk1", "doc")
	if !bytes.Contains([]byte(docs[0].Payload), []byte("mod_time")) ||
		!bytes.Contains([]byte(docs[0].Payload), []byte("provenance")) ||
		!bytes.Contains([]byte(docs[0].Payload), []byte("source")) {
		t.Errorf("doc payload missing mod_time/provenance/source: %s", docs[0].Payload)
	}

	resp, err = http.Post(srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for _, kind := range []string{"story", "task", "doc", "ledger_event", "seat", "identity", "settings"} {
		items, err := s.ListItems(t.Context(), "rk1", kind)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != counts[kind] {
			t.Errorf("after re-push kind %s count = %d, want %d", kind, len(items), counts[kind])
		}
	}
	if len(doorbells) == 0 {
		t.Error("expected OnChange doorbells")
	}
}

func TestIngestFiresOnIngest(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	var keys []string
	h := &mirror.IngestHandler{Store: s, OnIngest: func(repoKey string, _ mirror.IngestOrigin) { keys = append(keys, repoKey) }}
	mux := http.NewServeMux()
	h.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	body, _ := json.Marshal(mirror.ChangeEvent{RepoKey: "rk1", Topic: "stories", Entity: "story", At: "t"})
	resp, err := http.Post(srv.URL+"/ingest/change", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	snap := mirror.Snapshot{
		RepoKey: "rk1",
		Stories: []json.RawMessage{[]byte(`{"id":"sty_a","title":"Hello"}`)},
	}
	body, _ = json.Marshal(snap)
	resp, err = http.Post(srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = http.Post(srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if len(keys) != 3 {
		t.Fatalf("OnIngest calls = %d, want 3 (change+snapshot+unchanged): %v", len(keys), keys)
	}
	for i, k := range keys {
		if k != "rk1" {
			t.Errorf("keys[%d] = %q", i, k)
		}
	}
}

func TestIngestRejectsNonPOST(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h := &mirror.IngestHandler{Store: s}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/ingest/change", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("got %d", rr.Code)
	}
}

func TestIngestPartialSnapshotLeavesOtherKinds(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h := &mirror.IngestHandler{Store: s}
	mux := http.NewServeMux()
	h.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	post := func(snap mirror.Snapshot) int {
		t.Helper()
		body, _ := json.Marshal(snap)
		resp, err := http.Post(srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	full := mirror.Snapshot{
		RepoKey:  "rk-partial",
		Slug:     "partial",
		Stories:  []json.RawMessage{[]byte(`{"id":"sty_old","title":"Old"}`)},
		Docs:     []json.RawMessage{[]byte(`{"name":"wf","kind":"workflows","body":"keep-me"}`)},
		Identity: json.RawMessage(`{"project_name":"p","repo_root":"/tmp/p","footer_email":""}`),
	}
	if code := post(full); code != 200 {
		t.Fatalf("full seed %d", code)
	}
	hash, err := s.SnapshotHash(t.Context(), "rk-partial")
	if err != nil || hash == "" {
		t.Fatalf("full path must set snap_hash, got %q err=%v", hash, err)
	}
	docsBefore, _ := s.ListItems(t.Context(), "rk-partial", "doc")
	if len(docsBefore) != 1 {
		t.Fatalf("docs before: %v", docsBefore)
	}

	light := mirror.Snapshot{
		RepoKey:      "rk-partial",
		Slug:         "partial",
		Kinds:        []string{"story", "task", "execution", "seat", "identity"},
		MergeKinds:   []string{"ledger_event"},
		Stories:      []json.RawMessage{[]byte(`{"id":"sty_new","title":"New"}`)},
		LedgerEvents: []json.RawMessage{[]byte(`{"id":"evt_1","story_id":"sty_new","kind":"status_transition"}`)},
		Identity:     json.RawMessage(`{"project_name":"p","repo_root":"/tmp/p","footer_email":""}`),
	}
	if code := post(light); code != 200 {
		t.Fatalf("light drain %d", code)
	}
	stories, _ := s.ListItems(t.Context(), "rk-partial", "story")
	if len(stories) != 1 || !bytes.Contains([]byte(stories[0].Payload), []byte("sty_new")) {
		t.Fatalf("stories after light: %v", stories)
	}
	docsAfter, _ := s.ListItems(t.Context(), "rk-partial", "doc")
	if len(docsAfter) != 1 || !bytes.Contains([]byte(docsAfter[0].Payload), []byte("keep-me")) {
		t.Fatalf("docs must survive light drain: %v", docsAfter)
	}
	led, _ := s.ListItems(t.Context(), "rk-partial", "ledger_event")
	if len(led) != 1 {
		t.Fatalf("merge ledger: %v", led)
	}
	hashAfter, _ := s.SnapshotHash(t.Context(), "rk-partial")
	if hashAfter == "" || hashAfter == hash {
		t.Fatalf("partial apply must move snap_hash to the new state, got %q (was %q)", hashAfter, hash)
	}
	want := mirror.StateDigest(mirror.Snapshot{
		RepoKey:      "rk-partial",
		Slug:         "partial",
		Stories:      light.Stories,
		Docs:         full.Docs,
		LedgerEvents: light.LedgerEvents,
		Identity:     full.Identity,
	})
	if hashAfter != want {
		t.Fatalf("snap_hash after partial apply = %q, want the state digest of the merged state %q", hashAfter, want)
	}
}

func confirmFresh(t *testing.T, base, repoKey, digest string) bool {
	t.Helper()
	body, _ := json.Marshal(mirror.ConfirmEvent{RepoKey: repoKey, Digest: digest})
	resp, err := http.Post(base+"/ingest/confirm", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirm: %s", resp.Status)
	}
	var out struct {
		Fresh bool `json:"fresh"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Fresh
}

func ingestServer(t *testing.T) (*mirror.Store, string) {
	t.Helper()
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	mux := http.NewServeMux()
	(&mirror.IngestHandler{Store: s}).Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return s, srv.URL
}

func postSnap(t *testing.T, base string, snap mirror.Snapshot) {
	t.Helper()
	body, _ := json.Marshal(snap)
	resp, err := http.Post(base+"/ingest/snapshot", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot: %s", resp.Status)
	}
}

var deltaKinds = []string{"seat", "identity", "doc"}
var deltaMergeKinds = []string{"story", "task", "execution", "queue", "ledger_event", "story_doc"}

func TestDeltaKeepsDigestMatchingState(t *testing.T) {
	s, base := ingestServer(t)
	ident := json.RawMessage(`{"project_name":"p","repo_root":"/tmp/p"}`)
	docs := []json.RawMessage{[]byte(`{"name":"wf","kind":"workflows","body":"b"}`)}
	seats := []json.RawMessage{[]byte(`{"id":"sty_a/s1","item":"sty_a"}`)}
	settings := json.RawMessage(`{"repo_root":"/tmp/p","rows":[]}`)
	a := json.RawMessage(`{"id":"sty_a","title":"A"}`)
	b := json.RawMessage(`{"id":"sty_b","title":"B"}`)
	e1 := json.RawMessage(`{"id":"evt_1","item":"sty_a"}`)
	before := mirror.Snapshot{
		RepoKey: "rk", Slug: "p", Stories: []json.RawMessage{a, b}, LedgerEvents: []json.RawMessage{e1},
		Docs: docs, Seats: seats, Settings: settings, Identity: ident,
	}
	postSnap(t, base, before)
	old := mirror.StateDigest(before)
	if h, _ := s.SnapshotHash(t.Context(), "rk"); h != old {
		t.Fatalf("full apply recorded %q, want %q", h, old)
	}

	a2 := json.RawMessage(`{"id":"sty_a","title":"A edited"}`)
	e2 := json.RawMessage(`{"id":"evt_2","item":"sty_a"}`)
	postSnap(t, base, mirror.Snapshot{
		RepoKey: "rk", Slug: "p", Kinds: deltaKinds, MergeKinds: deltaMergeKinds,
		Stories: []json.RawMessage{a2}, LedgerEvents: []json.RawMessage{e1, e2},
		Docs: docs, Seats: seats, Identity: ident,
	})

	after := mirror.StateDigest(mirror.Snapshot{
		RepoKey: "rk", Slug: "p", Stories: []json.RawMessage{a2, b}, LedgerEvents: []json.RawMessage{e1, e2},
		Docs: docs, Seats: seats, Settings: settings, Identity: ident,
	})
	if h, _ := s.SnapshotHash(t.Context(), "rk"); h != after {
		t.Fatalf("delta left snap_hash %q, want the digest of the new full state %q", h, after)
	}
	if !confirmFresh(t, base, "rk", after) {
		t.Error("a confirm with the new state's digest must answer fresh")
	}
	if confirmFresh(t, base, "rk", old) {
		t.Error("the pre-delta digest must no longer answer fresh")
	}
}

func TestFailedDeltaKeepsOldDigest(t *testing.T) {
	s, base := ingestServer(t)
	a := json.RawMessage(`{"id":"sty_a","title":"A"}`)
	full := mirror.Snapshot{RepoKey: "rk", Slug: "p", Stories: []json.RawMessage{a}}
	postSnap(t, base, full)
	h0, _ := s.SnapshotHash(t.Context(), "rk")
	if h0 == "" {
		t.Fatal("full seed recorded no hash")
	}
	a2 := `{"id":"sty_a","title":"A edited"}`
	newState := mirror.StateDigest(mirror.Snapshot{RepoKey: "rk", Slug: "p", Stories: []json.RawMessage{json.RawMessage(a2)}})
	merge := []mirror.KindRows{{Kind: "story", Items: []mirror.ItemRow{{ID: "sty_a", Payload: a2}}}}

	check := func(label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: the apply was meant to fail", label)
		}
		if h, _ := s.SnapshotHash(t.Context(), "rk"); h != h0 {
			t.Errorf("%s: snap_hash %q, want the pre-delta %q", label, h, h0)
		}
		if p, _ := s.GetItem(t.Context(), "rk", "story", "sty_a"); p != string(a) {
			t.Errorf("%s: story row %s, want it unchanged", label, p)
		}
		if confirmFresh(t, base, "rk", newState) {
			t.Errorf("%s: the new state's digest must not answer fresh", label)
		}
	}

	dupSeats := []mirror.KindRows{{Kind: "seat", Items: []mirror.ItemRow{{ID: "x", Payload: "{}"}, {ID: "x", Payload: "{}"}}}}
	err := s.ApplySnapshot(t.Context(), "rk", dupSeats, merge, time.Now(), false)
	var coll *mirror.CollisionError
	if !errors.As(err, &coll) {
		t.Fatalf("duplicate seat: got %v, want a CollisionError", err)
	}
	check("collision", err)

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	check("cancelled", s.ApplySnapshot(cancelled, "rk", nil, merge, time.Now(), false))
}

func TestApplySnapshotCancelledLeavesPriorState(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := t.Context()
	now := time.Now()
	if err := s.ReplaceKind(ctx, "rk", "story", []mirror.ItemRow{
		{ID: "sty_a", Payload: `{"id":"sty_a","title":"A"}`},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceKind(ctx, "rk", "doc", []mirror.ItemRow{
		{ID: "wf", Payload: `{"name":"wf","body":"old"}`},
	}, now); err != nil {
		t.Fatal(err)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	err = s.ApplySnapshot(cancelCtx, "rk",
		[]mirror.KindRows{
			{Kind: "story", Items: []mirror.ItemRow{{ID: "sty_b", Payload: `{"id":"sty_b"}`}}},
			{Kind: "doc", Items: []mirror.ItemRow{{ID: "wf", Payload: `{"name":"wf","body":"new"}`}}},
		},
		nil, now, false)
	if err == nil {
		t.Fatal("expected cancelled ApplySnapshot to fail")
	}
	stories, _ := s.ListItems(ctx, "rk", "story")
	if len(stories) != 1 || stories[0].ID != "sty_a" {
		t.Fatalf("story rows after cancelled apply: %v", stories)
	}
	docs, _ := s.ListItems(ctx, "rk", "doc")
	if len(docs) != 1 || !bytes.Contains([]byte(docs[0].Payload), []byte("old")) {
		t.Fatalf("doc rows after cancelled apply: %v", docs)
	}
}

func TestIngestSnapshotSlugConflict(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h := &mirror.IngestHandler{Store: s}
	mux := http.NewServeMux()
	h.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	post := func(snap mirror.Snapshot) (int, string) {
		t.Helper()
		body, _ := json.Marshal(snap)
		resp, err := http.Post(srv.URL+"/ingest/snapshot", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, string(raw)
	}

	first := mirror.Snapshot{
		RepoKey:  "x-aaaa",
		Slug:     "x",
		Identity: json.RawMessage(`{"project_name":"x","repo_root":"/tmp/x-a","footer_email":""}`),
	}
	code, _ := post(first)
	if code != 200 {
		t.Fatalf("first seed status %d", code)
	}

	code, body := post(mirror.Snapshot{
		RepoKey:  "x-bbbb",
		Slug:     "x",
		Identity: json.RawMessage(`{"project_name":"x","repo_root":"/tmp/x-b","footer_email":""}`),
	})
	if code != http.StatusConflict {
		t.Fatalf("collision status %d, want 409; body=%s", code, body)
	}
	for _, want := range []string{"x-aaaa", "/tmp/x-a", "x-bbbb", `slug "x"`} {
		if !strings.Contains(body, want) {
			t.Errorf("409 body missing %q: %s", want, body)
		}
	}

	code, _ = post(first)
	if code != 200 {
		t.Fatalf("re-push same key status %d", code)
	}

	code, _ = post(mirror.Snapshot{RepoKey: "empty-1", Slug: ""})
	if code != 200 {
		t.Fatalf("empty slug 1 status %d", code)
	}
	code, _ = post(mirror.Snapshot{RepoKey: "empty-2", Slug: ""})
	if code != 200 {
		t.Fatalf("empty slug 2 status %d", code)
	}
}

func TestIngestQueues(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var doorbells []string
	h := &mirror.IngestHandler{Store: s, OnChange: func(topic string) { doorbells = append(doorbells, topic) }}
	mux := http.NewServeMux()
	h.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	post := func(path string, v any) {
		t.Helper()
		body, _ := json.Marshal(v)
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s status %d", path, resp.StatusCode)
		}
	}
	ids := func() []string {
		rows, err := s.ListItems(t.Context(), "rk1", "queue")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	q := func(id string) json.RawMessage { return []byte(`{"id":"` + id + `","kind":"queue","title":"q"}`) }
	post("/ingest/snapshot", mirror.Snapshot{RepoKey: "rk1", Slug: "demo", Queues: []json.RawMessage{q("que_a"), q("que_b")},
		Identity: json.RawMessage(`{"project_name":"demo"}`)})
	if got := ids(); len(got) != 2 {
		t.Fatalf("full: %v", got)
	}
	if !slices.Contains(doorbells, "queues") {
		t.Fatalf("snapshot doorbells %v", doorbells)
	}
	post("/ingest/snapshot", mirror.Snapshot{RepoKey: "rk1", Slug: "demo", Queues: []json.RawMessage{q("que_c")},
		Kinds: []string{"identity"}, MergeKinds: []string{"queue"}, Identity: json.RawMessage(`{"project_name":"demo"}`)})
	if got := ids(); len(got) != 3 {
		t.Fatalf("delta merge: %v", got)
	}
	post("/ingest/snapshot", mirror.Snapshot{RepoKey: "rk1", Slug: "demo", Queues: []json.RawMessage{q("que_z")},
		Identity: json.RawMessage(`{"project_name":"demo"}`)})
	if got := ids(); len(got) != 1 || got[0] != "que_z" {
		t.Fatalf("full replace: %v", got)
	}
	doorbells = nil
	post("/ingest/change", mirror.ChangeEvent{RepoKey: "rk1", Topic: "queues", Entity: "queue", At: "t"})
	if !slices.Contains(doorbells, "queues") {
		t.Fatalf("change doorbells %v", doorbells)
	}
}

const (
	localPeer  = "127.0.0.1:5"
	remotePeer = "192.0.2.1:5"
)

type peerIngest struct {
	t    *testing.T
	s    *mirror.Store
	path string
	mux  *http.ServeMux
}

func newPeerIngest(t *testing.T) *peerIngest {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.db")
	s, err := mirror.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	mux := http.NewServeMux()
	(&mirror.IngestHandler{Store: s}).Mount(mux)
	return &peerIngest{t: t, s: s, path: path, mux: mux}
}

func (p *peerIngest) post(from, route string, v any) (int, string) {
	p.t.Helper()
	body, _ := json.Marshal(v)
	req := httptest.NewRequest(http.MethodPost, route, bytes.NewReader(body))
	req.RemoteAddr = from
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (p *peerIngest) snap(from string, snap mirror.Snapshot) {
	p.t.Helper()
	if code, body := p.post(from, "/ingest/snapshot", snap); code != http.StatusOK {
		p.t.Fatalf("snapshot from %s: %d %s", from, code, body)
	}
}

func (p *peerIngest) pushedLoopback(key string) int {
	p.t.Helper()
	db, err := sql.Open("sqlite", p.path)
	if err != nil {
		p.t.Fatal(err)
	}
	defer db.Close()
	var v int
	if err := db.QueryRow(`SELECT pushed_loopback FROM partitions WHERE repo_key = ?`, key).Scan(&v); err != nil {
		p.t.Fatal(err)
	}
	return v
}

const boardServer = "https://satelle.dev"

func boardSnap(key, column string) mirror.Snapshot {
	board, _ := json.Marshal(mirror.Board{Columns: []mirror.BoardColumn{{Name: column, Stories: []string{"sty_1"}}}})
	ident, _ := json.Marshal(mirror.IdentityMeta{ProjectName: "p", Hosted: &mirror.HostedMeta{Server: boardServer, Project: "prj_1"}})
	return mirror.Snapshot{
		RepoKey: key, Slug: key,
		Stories:  []json.RawMessage{json.RawMessage(`{"id":"sty_1","title":"` + column + `"}`)},
		Identity: ident,
		Board:    board,
	}
}

func TestIngestRefusesReadModelPartition(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, route string
		body        func(key string) any
	}{
		{"full snapshot", "/ingest/snapshot", func(key string) any { return boardSnap(key, "x") }},
		{"partial snapshot", "/ingest/snapshot", func(key string) any {
			return mirror.Snapshot{RepoKey: key, Kinds: []string{"story"}, Stories: []json.RawMessage{json.RawMessage(`{"id":"sty_x"}`)}}
		}},
		{"change", "/ingest/change", func(key string) any { return mirror.ChangeEvent{RepoKey: key, Topic: "stories"} }},
		{"remove", "/ingest/remove", func(key string) any { return mirror.RemoveEvent{RepoKey: key} }},
		{"confirm", "/ingest/confirm", func(key string) any { return mirror.ConfirmEvent{RepoKey: key, Digest: "d"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPeerIngest(t)
			key := mirror.ReadModelKey(boardServer, "prj_1")
			if err := p.s.TouchDevPartition(ctx, key, mirror.ProjectMeta{ID: "prj_1", Slug: "one", Server: boardServer}); err != nil {
				t.Fatal(err)
			}
			rows := []mirror.ItemRow{{ID: "sto_1/000000000001", Payload: `{"id":"e1"}`}}
			reqs := []mirror.ItemRow{{ID: "sto_1/req_1", Payload: `{"id":"req_1"}`}}
			if err := p.s.ApplyChain(ctx, key, "sto_1", "story", mirror.ItemRow{ID: "sto_1", Payload: `{"id":"sto_1"}`}, rows, reqs, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := p.s.MarkFresh(ctx, key, time.Now().Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			before, _, _ := p.s.GetPartition(ctx, key)
			for _, from := range []string{localPeer, remotePeer} {
				if code, body := p.post(from, tc.route, tc.body(key)); code != http.StatusForbidden {
					t.Fatalf("%s from %s: %d %s, want 403", tc.route, from, code, body)
				}
			}
			after, ok, _ := p.s.GetPartition(ctx, key)
			if !ok || after != before {
				t.Fatalf("partition changed: %+v -> %+v (ok=%v)", before, after, ok)
			}
			for kind, want := range map[string]int{"story": 1, mirror.KindRequest: 1, mirror.KindLedgerEvent: 1} {
				if n, _ := p.s.CountItems(ctx, key, kind); n != want {
					t.Errorf("%s rows = %d, want %d", kind, n, want)
				}
			}
			if got, _ := p.s.GetItem(ctx, key, "story", "sto_1"); got != `{"id":"sto_1"}` {
				t.Errorf("story row = %q", got)
			}
		})
	}
}

func TestSnapshotBoardReplacesKind(t *testing.T) {
	p := newPeerIngest(t)
	ctx := context.Background()
	withBoard := boardSnap("rk-board", "plan")
	p.snap(localPeer, withBoard)
	if n, _ := p.s.CountItems(ctx, "rk-board", mirror.KindBoard); n != 1 {
		t.Fatalf("board rows after a full snapshot with a board = %d, want 1", n)
	}
	without := withBoard
	without.Board = nil
	if mirror.StateDigest(without) == mirror.StateDigest(withBoard) {
		t.Fatal("StateDigest must differ when only the board differs")
	}
	p.snap(localPeer, without)
	if n, _ := p.s.CountItems(ctx, "rk-board", mirror.KindBoard); n != 0 {
		t.Fatalf("a full snapshot without a board left %d board row(s)", n)
	}
}

func TestPushLoopbackClearedByRemoteWrite(t *testing.T) {
	ctx := context.Background()
	const key = "rk-mixed"
	for _, tc := range []struct {
		name  string
		write func(p *peerIngest)
	}{
		{"remote full snapshot", func(p *peerIngest) { p.snap(remotePeer, boardSnap(key, "remote")) }},
		{"remote partial snapshot", func(p *peerIngest) {
			p.snap(remotePeer, mirror.Snapshot{RepoKey: key, Kinds: []string{"story"}, Stories: []json.RawMessage{json.RawMessage(`{"id":"sty_r"}`)}})
		}},
		{"remote change", func(p *peerIngest) {
			if code, body := p.post(remotePeer, "/ingest/change", mirror.ChangeEvent{RepoKey: key, Topic: "stories"}); code != http.StatusOK {
				t.Fatalf("change: %d %s", code, body)
			}
		}},
		{"remote remove", func(p *peerIngest) {
			if code, body := p.post(remotePeer, "/ingest/remove", mirror.RemoveEvent{RepoKey: key}); code != http.StatusOK {
				t.Fatalf("remove: %d %s", code, body)
			}
			p.snap(localPeer, mirror.Snapshot{RepoKey: key, Kinds: []string{"story"}, Stories: []json.RawMessage{json.RawMessage(`{"id":"sty_l"}`)}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPeerIngest(t)
			p.snap(localPeer, boardSnap(key, "local"))
			if got := p.pushedLoopback(key); got != 1 {
				t.Fatalf("after a loopback full snapshot pushed_loopback = %d, want 1", got)
			}
			if _, _, ok, _ := p.s.LoopbackBoard(ctx, boardServer, []string{"prj_1"}); !ok {
				t.Fatal("LoopbackBoard after a loopback full snapshot: ok=false")
			}
			tc.write(p)
			if got := p.pushedLoopback(key); got != 0 {
				t.Fatalf("pushed_loopback after %s = %d, want 0", tc.name, got)
			}
			if _, _, ok, _ := p.s.LoopbackBoard(ctx, boardServer, []string{"prj_1"}); ok {
				t.Fatalf("LoopbackBoard after %s: ok=true", tc.name)
			}
			onlyBoard := boardSnap(key, "local")
			onlyBoard.Kinds, onlyBoard.Identity = []string{mirror.KindBoard}, nil
			p.snap(localPeer, onlyBoard)
			if got := p.pushedLoopback(key); got != 0 {
				t.Fatalf("a loopback partial with board but not identity set pushed_loopback to %d", got)
			}
			p.snap(localPeer, boardSnap(key, "local-again"))
			if got := p.pushedLoopback(key); got != 1 {
				t.Fatalf("a loopback full snapshot left pushed_loopback at %d, want 1", got)
			}
			b, _, ok, _ := p.s.LoopbackBoard(ctx, boardServer, []string{"prj_1"})
			if !ok || len(b.Columns) != 1 || b.Columns[0].Name != "local-again" {
				t.Fatalf("LoopbackBoard = %+v ok=%v, want the local-again board", b, ok)
			}
		})
	}
}
