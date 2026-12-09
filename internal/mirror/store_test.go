package mirror_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/mirror"
)

func TestPartitionSeededOnlyByStoryReplace(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	now := time.Now()
	seeded := func(want bool, when string) {
		t.Helper()
		got, err := s.PartitionSeeded(ctx, "rk")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: seeded = %v, want %v", when, got, want)
		}
	}
	seeded(false, "unknown partition")
	if _, err := s.ApplyChange(ctx, "rk", "stories", now, false); err != nil {
		t.Fatal(err)
	}
	seeded(false, "after a change event created the partition")
	row := []mirror.ItemRow{{ID: "sty_1", Payload: `{"id":"sty_1"}`}}
	if err := s.ApplySnapshot(ctx, "rk", []mirror.KindRows{{Kind: "seat"}}, []mirror.KindRows{{Kind: "story", Items: row}}, now, false); err != nil {
		t.Fatal(err)
	}
	seeded(false, "after a merge-only story apply")
	if err := s.ReplaceKind(ctx, "rk", "story", row, now); err != nil {
		t.Fatal(err)
	}
	seeded(true, "after a story replace")
	if err := s.UpsertItems(ctx, "rk", "story", row, now); err != nil {
		t.Fatal(err)
	}
	seeded(true, "after a later merge-only apply")
}

func TestPartitionSeededMigratesPreExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE partitions (repo_key TEXT PRIMARY KEY, slug TEXT NOT NULL DEFAULT '', seq INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL, snap_hash TEXT NOT NULL DEFAULT '');
INSERT INTO partitions (repo_key, slug, seq, updated_at, snap_hash) VALUES ('rk', 'old', 3, '', 'abc');`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	s, err := mirror.Open(path)
	if err != nil {
		t.Fatalf("open pre-migration database: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	got, err := s.PartitionSeeded(context.Background(), "rk")
	if err != nil || got {
		t.Fatalf("pre-migration partition seeded = %v (err %v), want false", got, err)
	}
	if h, err := s.SnapshotHash(context.Background(), "rk"); err != nil || h != "" {
		t.Fatalf("legacy snap_hash = %q (err %v), want it reset to \"\"", h, err)
	}
}

func TestDeletePartitionClearsKindDigests(t *testing.T) {
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	now := time.Now()
	row := []mirror.ItemRow{{ID: "sty_1", Payload: `{"id":"sty_1"}`}}
	if _, err := s.TouchPush(ctx, "rk", "p", now, false); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceKind(ctx, "rk", "story", row, now); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.SnapshotHash(ctx, "rk"); h == "" {
		t.Fatal("setup: a story replace must record a hash")
	}
	if err := s.DeletePartition(ctx, "rk"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TouchPush(ctx, "rk", "p", now, false); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertItems(ctx, "rk", "story", row, now); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.SnapshotHash(ctx, "rk"); h != "" {
		t.Fatalf("a merge-only apply after delete recorded %q; the kind's sum is unknown, want \"\"", h)
	}
}

func TestMirrorPartitionedUpsertAndList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mirror.db")
	s, err := mirror.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	now := time.Now()

	if _, err := s.TouchPush(ctx, "repo-a", "alpha", now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TouchPush(ctx, "repo-b", "beta", now, false); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertItem(ctx, "repo-a", "story", "sty_1", map[string]any{"id": "sty_1", "title": "A"}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertItem(ctx, "repo-b", "story", "sty_1", map[string]any{"id": "sty_1", "title": "B"}, now); err != nil {
		t.Fatal(err)
	}

	a, err := s.ListItems(ctx, "repo-a", "story")
	if err != nil || len(a) != 1 {
		t.Fatalf("repo-a items = %v err=%v", a, err)
	}
	b, err := s.ListItems(ctx, "repo-b", "story")
	if err != nil || len(b) != 1 {
		t.Fatalf("repo-b items = %v err=%v", b, err)
	}
	if a[0].Payload == b[0].Payload {
		t.Error("partitions must not share item payloads")
	}

	parts, err := s.ListPartitions(ctx)
	if err != nil || len(parts) != 2 {
		t.Fatalf("partitions = %v err=%v", parts, err)
	}
}

func TestFindBySlug(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mirror.db")
	s, err := mirror.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	now := time.Now()
	if _, err := s.TouchPush(ctx, "rk1", "alpha", now, false); err != nil {
		t.Fatal(err)
	}
	p, ok, err := s.FindBySlug(ctx, "alpha")
	if err != nil || !ok || p.RepoKey != "rk1" {
		t.Fatalf("FindBySlug alpha = %+v ok=%v err=%v", p, ok, err)
	}
	_, ok, err = s.FindBySlug(ctx, "missing")
	if err != nil || ok {
		t.Fatalf("missing: ok=%v err=%v", ok, err)
	}
	_, ok, err = s.FindBySlug(ctx, "")
	if err != nil || ok {
		t.Fatalf("empty: ok=%v err=%v", ok, err)
	}
}

func TestDeletePartition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	s, err := mirror.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	now := time.Now()
	if _, err := s.TouchPush(ctx, "rk-del", "del", now, false); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertItem(ctx, "rk-del", "story", "sty_1", map[string]any{"id": "sty_1"}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePartition(ctx, "rk-del"); err != nil {
		t.Fatal(err)
	}
	parts, err := s.ListPartitions(ctx)
	if err != nil || len(parts) != 0 {
		t.Fatalf("parts after delete = %v err=%v", parts, err)
	}
	items, err := s.ListItems(ctx, "rk-del", "story")
	if err != nil || len(items) != 0 {
		t.Fatalf("items after delete = %v err=%v", items, err)
	}
	if err := s.DeletePartition(ctx, "rk-del"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePartition(ctx, ""); err == nil {
		t.Fatal("empty repo_key must error")
	}
}

func TestReplaceKindIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	s, err := mirror.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	now := time.Now()
	_ = s.UpsertItem(ctx, "r", "story", "old", map[string]string{"id": "old"}, now)

	items := []mirror.ItemRow{
		{ID: "new1", Payload: `{"id":"new1"}`},
		{ID: "new2", Payload: `{"id":"new2"}`},
	}
	if err := s.ReplaceKind(ctx, "r", "story", items, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceKind(ctx, "r", "story", items, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListItems(ctx, "r", "story")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v err=%v", got, err)
	}
	for _, g := range got {
		if g.ID == "old" {
			t.Error("old item should be deleted by replace")
		}
	}
}

func openPathStore(t *testing.T) (*mirror.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.db")
	s, err := mirror.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestStoreWritersRefuseReadModelPartition(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	story := []mirror.KindRows{{Kind: "story", Items: []mirror.ItemRow{{ID: "sty_1", Payload: `{"id":"sty_1"}`}}}}
	writers := map[string]func(s *mirror.Store, key string) error{
		"TouchPush":        func(s *mirror.Store, key string) error { _, err := s.TouchPush(ctx, key, "", now, true); return err },
		"TouchPush direct": func(s *mirror.Store, key string) error { _, err := s.TouchPush(ctx, key, "", now, false); return err },
		"ApplyChange": func(s *mirror.Store, key string) error {
			_, err := s.ApplyChange(ctx, key, "stories", now, false)
			return err
		},
		"ApplySnapshot":   func(s *mirror.Store, key string) error { return s.ApplySnapshot(ctx, key, story, nil, now, true) },
		"DeletePartition": func(s *mirror.Store, key string) error { return s.DeletePartition(ctx, key) },
		"MarkSeeded":      func(s *mirror.Store, key string) error { return s.MarkSeeded(ctx, key) },
	}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			s, _ := openPathStore(t)
			key := mirror.ReadModelKey("https://satelle.dev", "prj_1")
			if err := s.TouchDevPartition(ctx, key, mirror.ProjectMeta{ID: "prj_1"}); err != nil {
				t.Fatal(err)
			}
			if err := write(s, key); !errors.Is(err, mirror.ErrReadModelPartition) {
				t.Fatalf("%s on a read-model key: %v, want ErrReadModelPartition", name, err)
			}
			if _, ok, _ := s.GetPartition(ctx, key); !ok {
				t.Fatalf("%s removed the read-model partition", name)
			}
		})
	}
	t.Run("source dev under a plain key", func(t *testing.T) {
		s, path := openPathStore(t)
		if _, err := s.TouchPush(ctx, "rk-plain", "plain", now, false); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`UPDATE partitions SET source = 'dev' WHERE repo_key = 'rk-plain'`); err != nil {
			t.Fatal(err)
		}
		if err := s.ApplySnapshot(ctx, "rk-plain", story, nil, now, true); !errors.Is(err, mirror.ErrReadModelPartition) {
			t.Errorf("ApplySnapshot on a source='dev' row: %v", err)
		}
		before, _, _ := s.GetPartition(ctx, "rk-plain")
		if _, err := s.TouchPush(ctx, "rk-plain", "x", now, true); !errors.Is(err, mirror.ErrReadModelPartition) {
			t.Errorf("TouchPush on a source='dev' row: %v", err)
		}
		if after, _, _ := s.GetPartition(ctx, "rk-plain"); after != before {
			t.Errorf("TouchPush changed a source='dev' row: %+v -> %+v", before, after)
		}
		if n, _ := s.CountItems(ctx, "rk-plain", "story"); n != 0 {
			t.Errorf("refused ApplySnapshot wrote %d story rows", n)
		}
	})
}

func TestDevWritersRequireReadModelKey(t *testing.T) {
	ctx := context.Background()
	s, _ := openPathStore(t)
	if _, err := s.TouchPush(ctx, "rk-push", "push", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchDevPartition(ctx, "rk-push", mirror.ProjectMeta{ID: "p"}); err == nil {
		t.Error("TouchDevPartition accepted a plain key")
	}
	if err := s.ApplyChain(ctx, "rk-push", "sto_1", "story", mirror.ItemRow{ID: "sto_1", Payload: "{}"}, nil, nil, time.Now()); err == nil {
		t.Error("ApplyChain accepted a plain key")
	}
	if err := s.DeleteDevPartition(ctx, "rk-push"); err == nil {
		t.Error("DeleteDevPartition accepted a plain key")
	}
	if _, ok, _ := s.GetPartition(ctx, "rk-push"); !ok {
		t.Error("a refused dev writer removed the push partition")
	}
}

func TestDevPartitionsStayOffLanding(t *testing.T) {
	ctx := context.Background()
	s, _ := openPathStore(t)
	if _, err := s.TouchPush(ctx, "rk-push", "shared", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	dev := mirror.ReadModelKey("https://satelle.dev", "prj_1")
	if err := s.TouchDevPartition(ctx, dev, mirror.ProjectMeta{ID: "prj_1", Slug: "shared"}); err != nil {
		t.Fatal(err)
	}
	parts, _ := s.ListPartitions(ctx)
	if len(parts) != 1 || parts[0].RepoKey != "rk-push" {
		t.Errorf("ListPartitions = %+v, want only the push partition", parts)
	}
	details, _ := s.ListPartitionDetails(ctx)
	if len(details) != 1 || details[0].RepoKey != "rk-push" {
		t.Errorf("ListPartitionDetails = %+v, want only the push partition", details)
	}
	if p, ok, _ := s.FindBySlug(ctx, "shared"); !ok || p.RepoKey != "rk-push" {
		t.Errorf("FindBySlug = %+v ok=%v, want the push partition", p, ok)
	}
	devs, _ := s.ListDevPartitions(ctx)
	if len(devs) != 1 || devs[0].RepoKey != dev || devs[0].Project.ID != "prj_1" {
		t.Errorf("ListDevPartitions = %+v", devs)
	}
}

func TestApplyChainReplacesItemRows(t *testing.T) {
	ctx := context.Background()
	s, _ := openPathStore(t)
	key := mirror.ReadModelKey("https://satelle.dev", "prj_1")
	if err := s.TouchDevPartition(ctx, key, mirror.ProjectMeta{ID: "prj_1"}); err != nil {
		t.Fatal(err)
	}
	ev := func(item string, n int) mirror.ItemRow {
		return mirror.ItemRow{ID: mirror.EventRowID(item, n), Payload: `{"n":` + strconv.Itoa(n) + `}`}
	}
	now := time.Now()
	if err := s.ApplyChain(ctx, key, "sto_1", "story", mirror.ItemRow{Payload: `{"v":1}`},
		[]mirror.ItemRow{ev("sto_1", 1), ev("sto_1", 2)}, []mirror.ItemRow{{ID: "sto_1/req_a", Payload: "{}"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyChain(ctx, key, "sto_10", "story", mirror.ItemRow{Payload: `{"other":1}`}, []mirror.ItemRow{ev("sto_10", 1)}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyChain(ctx, key, "sto_1", "task", mirror.ItemRow{Payload: `{"v":2}`},
		[]mirror.ItemRow{ev("sto_1", 1), ev("sto_1", 2), ev("sto_1", 3)}, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetItem(ctx, key, "story", "sto_1"); err == nil {
		t.Error("the item's story row survived its move to task")
	}
	if got, _ := s.GetItem(ctx, key, "task", "sto_1"); got != `{"v":2}` {
		t.Errorf("task row = %q", got)
	}
	evs, _ := s.ListItemsPrefix(ctx, key, mirror.KindLedgerEvent, "sto_1/")
	if len(evs) != 3 || evs[2].ID != mirror.EventRowID("sto_1", 3) {
		t.Errorf("sto_1 events = %+v, want three in order", evs)
	}
	if n, _ := s.CountItems(ctx, key, mirror.KindRequest); n != 0 {
		t.Errorf("request rows = %d, want the item's replaced by none", n)
	}
	if other, _ := s.ListItemsPrefix(ctx, key, mirror.KindLedgerEvent, "sto_10/"); len(other) != 1 {
		t.Errorf("sto_10's events were touched: %+v", other)
	}
	if err := s.DeleteDevPartition(ctx, key); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountItems(ctx, key, mirror.KindLedgerEvent); n != 0 {
		t.Errorf("DeleteDevPartition left %d event rows", n)
	}
}

func diffRows(events, stories int) []mirror.KindRows {
	kinds := []mirror.KindRows{{Kind: "story"}, {Kind: "ledger_event"}, {Kind: "story_doc"}, {Kind: "doc"}}
	for i := range stories {
		id := "sty_" + strconv.Itoa(i)
		kinds[0].Items = append(kinds[0].Items, mirror.ItemRow{ID: id, Payload: `{"id":"` + id + `"}`})
		kinds[2].Items = append(kinds[2].Items, mirror.ItemRow{ID: id + "/plan", Payload: `{"id":"` + id + `/plan","body":"v1"}`})
		kinds[3].Items = append(kinds[3].Items, mirror.ItemRow{ID: "docs/" + id + ".md", Payload: `{"path":"docs/` + id + `.md"}`})
	}
	for i := range events {
		id := "evt_" + strconv.Itoa(i)
		kinds[1].Items = append(kinds[1].Items, mirror.ItemRow{ID: id, Payload: `{"id":"` + id + `"}`})
	}
	return kinds
}

func rowsWrittenAt(t *testing.T, path, repoKey string, at time.Time) int {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM items WHERE repo_key = ? AND updated_at = ?`, repoKey, at.UTC().Format(time.RFC3339Nano)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func digestOfRows(kinds []mirror.KindRows) string {
	var snap mirror.Snapshot
	for _, kr := range kinds {
		for _, it := range kr.Items {
			switch kr.Kind {
			case "story":
				snap.Stories = append(snap.Stories, []byte(it.Payload))
			case "ledger_event":
				snap.LedgerEvents = append(snap.LedgerEvents, []byte(it.Payload))
			case "story_doc":
				snap.StoryDocs = append(snap.StoryDocs, []byte(it.Payload))
			case "doc":
				snap.Docs = append(snap.Docs, []byte(it.Payload))
			}
		}
	}
	return mirror.StateDigest(snap)
}

func TestFullPushWritesOnlyChangedRows(t *testing.T) {
	ctx := context.Background()
	s, path := openPathStore(t)
	const key = "rk-diff"
	t1 := time.Now().Add(-time.Hour)
	if _, err := s.TouchPush(ctx, key, "", t1, false); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplySnapshot(ctx, key, diffRows(2000, 50), nil, t1, false); err != nil {
		t.Fatal(err)
	}
	if n := rowsWrittenAt(t, path, key, t1); n != 2150 {
		t.Fatalf("seed wrote %d rows, want 2150", n)
	}

	next := diffRows(2001, 50)
	next[2].Items[7].Payload = `{"id":"sty_7/plan","body":"v2"}`
	t2 := t1.Add(time.Minute)
	if err := s.ApplySnapshot(ctx, key, next, nil, t2, false); err != nil {
		t.Fatal(err)
	}
	if n := rowsWrittenAt(t, path, key, t2); n != 2 {
		t.Fatalf("a push changed by one event and one story doc rewrote %d rows, want 2", n)
	}
	if n := rowsWrittenAt(t, path, key, t1); n != 2149 {
		t.Fatalf("%d unchanged rows kept their first updated_at, want 2149", n)
	}
	if got, err := s.GetItem(ctx, key, "story_doc", "sty_7/plan"); err != nil || got != `{"id":"sty_7/plan","body":"v2"}` {
		t.Fatalf("changed story doc = %q (%v)", got, err)
	}
	if _, err := s.GetItem(ctx, key, "ledger_event", "evt_2000"); err != nil {
		t.Fatalf("added event missing: %v", err)
	}

	without := diffRows(2001, 50)
	without[2].Items[7].Payload = `{"id":"sty_7/plan","body":"v2"}`
	without[0].Items = without[0].Items[1:]
	t3 := t2.Add(time.Minute)
	if err := s.ApplySnapshot(ctx, key, without, nil, t3, false); err != nil {
		t.Fatal(err)
	}
	if n := rowsWrittenAt(t, path, key, t3); n != 0 {
		t.Fatalf("a push that only removed a story wrote %d rows", n)
	}
	if _, err := s.GetItem(ctx, key, "story", "sty_0"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("removed story still stored: %v", err)
	}
	if n, _ := s.CountItems(ctx, key, "story"); n != 49 {
		t.Fatalf("story rows %d, want 49", n)
	}
	if h, err := s.SnapshotHash(ctx, key); err != nil || h != digestOfRows(without) {
		t.Fatalf("snapshot hash %q (%v), want the digest of the last push", h, err)
	}
}

func TestRowHashBackfillOnFirstFullPush(t *testing.T) {
	ctx := context.Background()
	s, path := openPathStore(t)
	const key = "rk-backfill"
	t1 := time.Now().Add(-time.Hour)
	if _, err := s.TouchPush(ctx, key, "", t1, false); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplySnapshot(ctx, key, diffRows(300, 5), nil, t1, false); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE items SET row_hash = ''`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	t2 := t1.Add(time.Minute)
	if err := s.ApplySnapshot(ctx, key, diffRows(301, 5), nil, t2, false); err != nil {
		t.Fatal(err)
	}
	if n := rowsWrittenAt(t, path, key, t2); n != 301 {
		t.Fatalf("the first push after the upgrade rewrote %d rows, want the 301 rows of the changed kind", n)
	}
	t3 := t2.Add(time.Minute)
	if err := s.ApplySnapshot(ctx, key, diffRows(301, 5), nil, t3, false); err != nil {
		t.Fatal(err)
	}
	if n := rowsWrittenAt(t, path, key, t3); n != 0 {
		t.Fatalf("an identical push after the backfill wrote %d rows", n)
	}
	t4 := t3.Add(time.Minute)
	if err := s.ApplySnapshot(ctx, key, diffRows(302, 5), nil, t4, false); err != nil {
		t.Fatal(err)
	}
	if n := rowsWrittenAt(t, path, key, t4); n != 1 {
		t.Fatalf("one added event after the backfill wrote %d rows, want 1", n)
	}
}
