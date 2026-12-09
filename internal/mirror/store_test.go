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
