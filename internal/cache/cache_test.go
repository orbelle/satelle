package cache

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func ptr[T any](v T) *T { return &v }

type snapshot struct {
	Items  []item.Item
	Events []ledger.Event
	Seats  []item.Seat
	Atts   []item.Attachment
}

func snap(t *testing.T, c *Cache) snapshot {
	t.Helper()
	items, err := c.Items(Query{})
	if err != nil {
		t.Fatal(err)
	}
	events, _ := c.Events("", "")
	seats, _ := c.Seats("", "")
	atts, _ := c.Attachments("a")
	return snapshot{items, events, seats, atts}
}

func TestSyncQueryRebuild(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k1"), Title: ptr("A"), Status: ptr("s0"), Tags: ptr([]string{"x", "y"}), Category: ptr("cat"), Workflow: ptr("w1"), Assignees: ptr([]string{"ann", "bob"})})
	l.Append("b", item.KindCreated, "me", item.Fields{Kind: ptr("k2"), Title: ptr("B"), Status: ptr("s0"), Parent: ptr("a"), Workflow: ptr("w2")})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	l.Append("a", item.KindTransitioned, "me", item.Move{From: "s0", To: "s1"})
	l.Append("a", item.KindSeatBound, "me", item.Seat{Session: "sess", Location: "local:/x", Base: "h", Machine: "m1", Host: "h1", User: "ada@x.io"})
	l.Append("a", item.KindAttachmentAdd, "me", item.Attachment{Name: "n", SHA256: "ab", Size: 2, MediaType: "text/plain"})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}

	check := func(q Query, want ...string) {
		t.Helper()
		got, err := c.Items(q)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, it := range got {
			ids = append(ids, it.ID)
		}
		if !reflect.DeepEqual(ids, want) {
			t.Fatalf("%+v: got %v want %v", q, ids, want)
		}
	}
	check(Query{Status: "s1"}, "a")
	check(Query{Kind: "k2"}, "b")
	check(Query{Tag: "y"}, "a")
	check(Query{Category: "cat"}, "a")
	check(Query{Parent: "a"}, "b")
	check(Query{Workflow: "w2"}, "b")
	check(Query{Tag: "nope"})

	if ev, _ := c.Events("a", item.KindTransitioned); len(ev) != 1 {
		t.Fatalf("events by kind: %d", len(ev))
	}
	if s, _ := c.Seats("sess", ""); len(s) != 1 || s[0].Item != "a" || s[0].Machine != "m1" || s[0].Host != "h1" || s[0].User != "ada@x.io" {
		t.Fatalf("seats %+v", s)
	}
	if it, ok, _ := c.Item("a"); !ok || it.Status != "s1" || len(it.Tags) != 2 || !reflect.DeepEqual(it.Assignees, []string{"ann", "bob"}) {
		t.Fatalf("item %+v", it)
	}

	before := snap(t, c)
	if err := c.Rebuild(l); err != nil {
		t.Fatal(err)
	}
	after := snap(t, c)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("rebuild differs:\n%+v\n%+v", before, after)
	}
	if len(after.Events) != 5 || len(after.Atts) != 1 {
		t.Fatalf("counts %d %d", len(after.Events), len(after.Atts))
	}
}

func eventIDs(events []ledger.Event) []string {
	var ids []string
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	return ids
}

func noDuplicateIDs(t *testing.T, c *Cache) {
	t.Helper()
	rows, err := c.db.Query(`SELECT id, COUNT(*) FROM events GROUP BY id HAVING COUNT(*) > 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			t.Fatal(err)
		}
		t.Errorf("event %s indexed %d times", id, n)
	}
}

func TestReingestIsNoOp(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("A"), Status: ptr("s0")})
	l.Append("a", item.KindTransitioned, "me", item.Move{From: "s0", To: "s1"})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	var stale int64
	if err := c.db.QueryRow(`SELECT offset FROM files WHERE item = 'a'`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	l.Append("a", item.KindTransitioned, "me", item.Move{From: "s1", To: "s2"})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE files SET offset = ? WHERE item = 'a'`, stale); err != nil {
		t.Fatal(err)
	}
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	got, err := c.Events("a", "")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := l.Read("a")
	if !reflect.DeepEqual(eventIDs(got), eventIDs(want)) || len(got) != 3 {
		t.Fatalf("events %v want %v", eventIDs(got), eventIDs(want))
	}
	noDuplicateIDs(t, c)
}

func TestChainEventsKeepsChainOrderAcrossKinds(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	at := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	l.Now = func() time.Time { return at }
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var want []string
	add := func(itemID, kind string, payload any) {
		t.Helper()
		e, err := l.Append(itemID, kind, "me", payload)
		if err != nil {
			t.Fatal(err)
		}
		if kind == item.KindRequestAnswered || kind == item.KindRequestActioned {
			want = append(want, e.ID)
		}
	}
	add("b", item.KindCreated, item.Fields{Kind: ptr("k"), Title: ptr("B")})
	add("b", item.KindRequestAnswered, item.RequestAnswered{Request: "req_b", Option: "a"})
	add("a", item.KindCreated, item.Fields{Kind: ptr("k"), Title: ptr("A")})
	add("a", item.KindRequestAnswered, item.RequestAnswered{Request: "req_a", Option: "a"})
	add("a", item.KindRequestNoted, item.RequestNoted{Request: "req_a", Body: "n"})
	add("a", item.KindRequestActioned, item.RequestActioned{Request: "req_a", Answer: "x"})
	add("a", item.KindRequestAnswered, item.RequestAnswered{Request: "req_a", Option: "b"})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	got, err := c.ChainEvents(item.KindRequestAnswered, item.KindRequestActioned)
	if err != nil {
		t.Fatal(err)
	}
	want = append(want[1:], want[0])
	if !reflect.DeepEqual(eventIDs(got), want) {
		t.Fatalf("events %v want %v (item, then chain order)", eventIDs(got), want)
	}
	if none, err := c.ChainEvents(); err != nil || none != nil {
		t.Fatalf("no kinds: %v %v", none, err)
	}
}

func TestSchemaRejectsDuplicateEventID(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	e, _ := l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("A")})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	_, err = c.db.Exec(`INSERT INTO events (id, item, kind, at, actor, payload, prev, hash) VALUES (?,?,?,?,?,?,?,?)`,
		e.ID, e.Item, e.Kind, ts(e.At), e.Actor, string(e.Payload), e.Prev, e.Hash)
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("duplicate insert: %v", err)
	}
}

const v2Schema = `
CREATE TABLE files (item TEXT PRIMARY KEY, offset INTEGER NOT NULL);
CREATE TABLE items (
	id TEXT PRIMARY KEY, kind TEXT, title TEXT, body TEXT, criteria TEXT, status TEXT,
	tags TEXT, parent TEXT, category TEXT, workflow TEXT, assignee TEXT, inputs TEXT, trigger TEXT, base TEXT,
	created_at TEXT, updated_at TEXT);
CREATE TABLE item_tags (item TEXT NOT NULL, tag TEXT NOT NULL);
CREATE TABLE events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT, item TEXT, kind TEXT, at TEXT,
	actor TEXT, payload TEXT, prev TEXT, hash TEXT);
CREATE INDEX events_item ON events(item, kind);
CREATE TABLE seats (
	item TEXT, session TEXT, location TEXT, base TEXT, bound_at TEXT, PRIMARY KEY (item, session));
CREATE TABLE attachments (
	item TEXT, name TEXT, sha256 TEXT, size INTEGER, media_type TEXT, at TEXT, actor TEXT);
PRAGMA user_version = 2;`

func TestOldCacheIsRebuiltOnSchemaBump(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	e, _ := l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("A")})
	size, _ := l.Size("a")

	path := filepath.Join(dir, "cache.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(v2Schema); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := db.Exec(`INSERT INTO events (id, item, kind, at, actor, payload, prev, hash) VALUES (?,?,?,?,?,?,?,?)`,
			e.ID, e.Item, e.Kind, ts(e.At), e.Actor, string(e.Payload), e.Prev, e.Hash); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO files (item, offset) VALUES ('a', ?)`, size); err != nil {
		t.Fatal(err)
	}
	db.Close()

	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	got, _ := c.Events("a", "")
	if len(got) != 1 || got[0].ID != e.ID {
		t.Fatalf("events after rebuild %v", eventIDs(got))
	}
	var version int
	if err := c.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version %d (%v)", version, err)
	}
	noDuplicateIDs(t, c)
}

func TestConcurrentSyncIngestsEachEventOnce(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	path := filepath.Join(dir, "cache.db")
	c1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if err := c1.Sync(l); err != nil {
		t.Fatal(err)
	}
	if err := c2.Sync(l); err != nil {
		t.Fatal(err)
	}

	items := []string{"a", "b"}
	appended := 0
	for round := 0; round < 50; round++ {
		id := items[round%len(items)]
		if round < len(items) {
			l.Append(id, item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr(id), Status: ptr("s0")})
		} else {
			l.Append(id, item.KindTransitioned, "me", item.Move{From: "s0", To: "s0"})
		}
		appended++
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, c := range []*Cache{c1, c2} {
			wg.Add(1)
			go func(i int, c *Cache) {
				defer wg.Done()
				<-start
				errs[i] = c.Sync(l)
			}(i, c)
		}
		close(start)
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
	}

	noDuplicateIDs(t, c1)
	all, err := c1.Events("", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != appended {
		t.Fatalf("cache holds %d events, ledger %d", len(all), appended)
	}
	for _, id := range items {
		got, _ := c1.Events(id, "")
		want, _ := l.Read(id)
		if !reflect.DeepEqual(eventIDs(got), eventIDs(want)) {
			t.Fatalf("%s: cache %v ledger %v", id, eventIDs(got), eventIDs(want))
		}
	}
}

func masterNames(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type IN ('table', 'index')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names[n] = true
	}
	return names
}

func TestOlderBinaryRefusesNewerCache(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("A"), Status: ptr("s0")})
	l.Append("a", item.KindTransitioned, "me", item.Move{From: "s0", To: "s1"})
	path := filepath.Join(dir, "cache.db")
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	c.Close()

	newer := schemaVersion + 1
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, newer)); err != nil {
		t.Fatal(err)
	}
	counts := func() (events, items int) {
		t.Helper()
		if err := db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&events); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&items); err != nil {
			t.Fatal(err)
		}
		return
	}
	events0, items0 := counts()
	if events0 != 2 || items0 != 1 {
		t.Fatalf("setup counts events %d items %d", events0, items0)
	}

	c, err = Open(path)
	if err == nil {
		c.Close()
		t.Fatal("an older binary opened a newer cache")
	}
	var tooNew *SchemaTooNewError
	if !errors.As(err, &tooNew) {
		t.Fatalf("error %v is not a SchemaTooNewError", err)
	}
	if tooNew.Cache != newer || tooNew.Binary != schemaVersion {
		t.Fatalf("versions cache %d binary %d", tooNew.Cache, tooNew.Binary)
	}
	msg := err.Error()
	for _, want := range []string{fmt.Sprintf("v%d", newer), fmt.Sprintf("v%d", schemaVersion), buildinfo.Resolve().Name} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q does not name %q", msg, want)
		}
	}

	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != newer {
		t.Fatalf("user_version %d (%v), want %d", version, err, newer)
	}
	names := masterNames(t, db)
	for _, want := range append(append([]string{}, tables...), "events_id") {
		if !names[want] {
			t.Errorf("%s was dropped", want)
		}
	}
	if events, items := counts(); events != events0 || items != items0 {
		t.Fatalf("counts events %d items %d, want %d %d", events, items, events0, items0)
	}
	db.Close()
}

func TestCacheOpenHelperProcess(t *testing.T) {
	dbPath := os.Getenv("SATELLE_CACHE_HELPER_DB")
	if dbPath == "" {
		return
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "helper:", err)
		os.Exit(1)
	}
	l, err := ledger.Open(os.Getenv("SATELLE_CACHE_HELPER_LEDGER"))
	if err != nil {
		fail(err)
	}
	c, err := Open(dbPath)
	if err != nil {
		fail(err)
	}
	if err := c.Sync(l); err != nil {
		fail(err)
	}
	if err := c.Close(); err != nil {
		fail(err)
	}
	os.Exit(0)
}

func TestConcurrentOpenDuringMigration(t *testing.T) {
	const procs, rounds = 4, 10
	dir := t.TempDir()
	ledgerDir := filepath.Join(dir, "ledger")
	l, err := ledger.Open(ledgerDir)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("i%d", i)
		l.Append(id, item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr(id), Status: ptr("s0")})
		l.Append(id, item.KindTransitioned, "me", item.Move{From: "s0", To: "s1"})
		l.Append(id, item.KindTransitioned, "me", item.Move{From: "s1", To: "s2"})
		total += 3
	}

	for round := 0; round < rounds; round++ {
		path := filepath.Join(dir, fmt.Sprintf("cache-%d.db", round))
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(v2Schema); err != nil {
			t.Fatal(err)
		}
		db.Close()

		cmds := make([]*exec.Cmd, procs)
		outs := make([]*strings.Builder, procs)
		for i := range cmds {
			cmd := exec.Command(os.Args[0], "-test.run=^TestCacheOpenHelperProcess$", "-test.count=1")
			cmd.Env = append(os.Environ(), "SATELLE_CACHE_HELPER_DB="+path, "SATELLE_CACHE_HELPER_LEDGER="+ledgerDir)
			outs[i] = &strings.Builder{}
			cmd.Stdout, cmd.Stderr = outs[i], outs[i]
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			cmds[i] = cmd
		}
		for i, cmd := range cmds {
			if err := cmd.Wait(); err != nil {
				t.Errorf("round %d: opener %d: %v\n%s", round, i, err, outs[i].String())
			}
		}
		if t.Failed() {
			t.FailNow()
		}

		c, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var version int
		if err := c.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
			t.Fatalf("round %d: user_version %d (%v)", round, version, err)
		}
		if !masterNames(t, c.db)["events_id"] {
			t.Fatalf("round %d: events_id index missing", round)
		}
		noDuplicateIDs(t, c)
		all, err := c.Events("", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(all) != total {
			t.Fatalf("round %d: cache holds %d events, ledger %d", round, len(all), total)
		}
		c.Close()
	}
}

// openResult is what one opener in waitOutLongMigration reports: the error
// Open (or Close) returned, and whether the migrating opener had already been
// released when it returned.
type openResult struct {
	err          error
	afterRelease bool
}

func earlyReturn(r openResult) error {
	return fmt.Errorf("opener returned before the migrating opener released the write lock (err: %v); Open stopped waiting for the migration", r.err)
}

// waitOutLongMigration holds the migration write lock in one opener while
// three more contend for it, and proves the wait by order: no other opener
// returns before the lock holder is released, and each returns without error
// after it. It returns the cache path and the first violation, or nil.
func waitOutLongMigration(t *testing.T) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cache.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(v2Schema); err != nil {
		t.Fatal(err)
	}
	db.Close()

	locked, release := make(chan struct{}), make(chan struct{})
	busied := make(chan struct{}, 64)
	var once sync.Once
	afterMigrateLock = func() {
		first := false
		once.Do(func() { first = true })
		if first {
			close(locked)
			<-release
		}
	}
	onMigrateBusy = func() {
		select {
		case busied <- struct{}{}:
		default:
		}
	}
	t.Cleanup(func() { afterMigrateLock, onMigrateBusy = nil, nil })

	const others = 3
	var released atomic.Bool
	results := make(chan openResult, others+1)
	open := func() {
		c, err := Open(path)
		if err == nil {
			err = c.Close()
		}
		results <- openResult{err: err, afterRelease: released.Load()}
	}
	go open()
	select {
	case <-locked:
	case <-time.After(60 * time.Second):
		t.Fatal("the migrating opener never took the write lock")
	}
	for i := 0; i < others; i++ {
		go open()
	}

	var violation error
	var collected []openResult
	for busy := 0; busy < others && violation == nil; {
		select {
		case <-busied:
			busy++
		case r := <-results:
			collected = append(collected, r)
			violation = earlyReturn(r)
		case <-time.After(60 * time.Second):
			violation = fmt.Errorf("only %d of %d openers waited out the busy timeout", busy, others)
		}
	}

	released.Store(true)
	close(release)
	for len(collected) < others+1 {
		select {
		case r := <-results:
			collected = append(collected, r)
		case <-time.After(60 * time.Second):
			return path, fmt.Errorf("only %d of %d openers returned after the write lock was released", len(collected), others+1)
		}
	}
	if violation != nil {
		return path, violation
	}
	for _, r := range collected {
		if !r.afterRelease {
			return path, earlyReturn(r)
		}
		if r.err != nil {
			return path, fmt.Errorf("opener: %v", r.err)
		}
	}
	return path, nil
}

func TestOpenWaitsOutLongMigration(t *testing.T) {
	path, err := waitOutLongMigration(t)
	if err != nil {
		t.Fatal(err)
	}

	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var version int
	if err := c.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version %d (%v)", version, err)
	}
	if !masterNames(t, c.db)["events_id"] {
		t.Fatal("events_id index missing")
	}
}

func TestOpenEarlyReturnFailsLongMigrationWait(t *testing.T) {
	saved := migrateWait
	migrateWait = 0
	t.Cleanup(func() { migrateWait = saved })
	_, err := waitOutLongMigration(t)
	if err == nil || !strings.Contains(err.Error(), "opener returned before the migrating opener released the write lock") {
		t.Fatalf("an Open that gives up on its first busy was not named as an early return: %v", err)
	}
}

func TestItemRepoRoundTrips(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("A"), Repo: ptr("web")})
	l.Append("b", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("B")})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	a, ok, err := c.Item("a")
	if err != nil || !ok || a.Repo != "web" {
		t.Fatalf("a %+v %v %v", a, ok, err)
	}
	b, ok, err := c.Item("b")
	if err != nil || !ok || b.Repo != "" || b.Target() != "self" {
		t.Fatalf("b %+v %v %v", b, ok, err)
	}
}

func TestItemTerminalMarkRoundTrips(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("A"), Status: ptr("s0")})
	l.Append("a", item.KindTransitioned, "me", item.Move{From: "s0", To: "done", Terminal: true})
	l.Append("b", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("B"), Status: ptr("s0")})
	l.Append("b", item.KindTransitioned, "me", item.Move{From: "s0", To: "s1"})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	if a, ok, err := c.Item("a"); err != nil || !ok || a.Status != "done" || !a.TerminalMark {
		t.Fatalf("a %+v %v %v, want the terminal mark", a, ok, err)
	}
	if b, ok, err := c.Item("b"); err != nil || !ok || b.Status != "s1" || b.TerminalMark {
		t.Fatalf("b %+v %v %v, want no terminal mark", b, ok, err)
	}
}

func TestAttachmentOriginRoundTrips(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k1"), Title: ptr("A")})
	l.Append("a", item.KindAttachmentAdd, "me", item.Attachment{Name: "before", SHA256: "aa", Size: 1, MediaType: "text/plain"})
	o := ledger.Origin{Machine: "m1", Role: ledger.RoleSession, Harness: "h1", Worktree: "/w", Identity: "ada@example.com"}
	l.Origin = &o
	l.Append("a", item.KindAttachmentAdd, "me", item.Attachment{Name: "after", SHA256: "bb", Size: 1, MediaType: "text/plain"})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	atts, err := c.Attachments("a")
	if err != nil {
		t.Fatal(err)
	}
	if len(atts) != 2 {
		t.Fatalf("attachments %+v", atts)
	}
	if atts[0].Origin != nil {
		t.Fatalf("pre-origin attachment origin %+v, want none", atts[0].Origin)
	}
	if atts[1].Origin == nil || *atts[1].Origin != o {
		t.Fatalf("attachment origin %+v, want %+v", atts[1].Origin, o)
	}
}

func authoredLedger(t *testing.T, dir string) *ledger.Store {
	t.Helper()
	l, err := ledger.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.Origin = &ledger.Origin{Machine: "m", Role: "session", Worktree: "/w", Identity: "ada@example.com", Principal: "usr_1"}
	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("A"), Status: ptr("s0")})
	l.Origin = &ledger.Origin{Machine: "m", Role: "performer", Harness: "claude", Worktree: "/w", Identity: "ada@example.com", Principal: "usr_1"}
	l.Append("a", item.KindUpdated, "me", item.Fields{Title: ptr("A2")})
	l.Origin = &ledger.Origin{Machine: "m", Role: "session", Worktree: "/w", Identity: "bob@example.com", Principal: "usr_2"}
	l.Append("b", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("B"), Status: ptr("s1")})
	l.Origin = nil
	l.Append("c", item.KindCreated, "me", item.Fields{Kind: ptr("k"), Title: ptr("C"), Status: ptr("s0")})
	return l
}

func wantAuthors() map[string][]item.Author {
	return map[string][]item.Author{
		"a": {{Principal: "usr_1", Identity: "ada@example.com", Harnesses: []string{"claude"}, Roles: []string{"performer", "session"}}},
		"b": {{Principal: "usr_2", Identity: "bob@example.com", Harnesses: []string{}, Roles: []string{"session"}}},
	}
}

func TestAuthorsFoldIntoTheCache(t *testing.T) {
	dir := t.TempDir()
	l := authoredLedger(t, dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	all, err := c.Authors("")
	if err != nil || !reflect.DeepEqual(all, wantAuthors()) {
		t.Fatalf("Authors(\"\") = %+v (%v)", all, err)
	}
	one, err := c.Authors("a")
	if err != nil || !reflect.DeepEqual(one, map[string][]item.Author{"a": wantAuthors()["a"]}) {
		t.Fatalf("Authors(a) = %+v (%v)", one, err)
	}
	if err := c.Rebuild(l); err != nil {
		t.Fatal(err)
	}
	if all, _ := c.Authors(""); !reflect.DeepEqual(all, wantAuthors()) {
		t.Fatalf("after rebuild %+v", all)
	}
}

func TestPrincipalQueryFiltersWithinOtherFilters(t *testing.T) {
	dir := t.TempDir()
	l := authoredLedger(t, dir)
	l.Origin = &ledger.Origin{Machine: "m", Role: "session", Worktree: "/w", Identity: "bob@example.com", Principal: "usr_2"}
	l.Append("a", item.KindUpdated, "me", item.Fields{Category: ptr("cat")})
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	ids := func(q Query) []string {
		items, err := c.Items(q)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	for _, tc := range []struct {
		q    Query
		want []string
	}{
		{Query{Principal: "usr_1"}, []string{"a"}},
		{Query{Principal: "usr_2"}, []string{"a", "b"}},
		{Query{Principal: "usr_2", Status: "s1"}, []string{"b"}},
		{Query{Principal: "usr_2", Category: "cat"}, []string{"a"}},
		{Query{Principal: "usr_3"}, []string{}},
	} {
		if got := ids(tc.q); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v: %v, want %v", tc.q, got, tc.want)
		}
	}
}

func TestV6CacheMigratesAndRefillsAuthors(t *testing.T) {
	dir := t.TempDir()
	l := authoredLedger(t, dir)
	path := filepath.Join(dir, "cache.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	var v6 []string
	for _, line := range strings.Split(schema, "\n") {
		if !strings.Contains(line, "authors") {
			v6 = append(v6, line)
		}
	}
	if _, err := db.Exec(strings.Join(v6, "\n") + "\nPRAGMA user_version = 6;"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		size, _ := l.Size(id)
		if _, err := db.Exec(`INSERT INTO files (item, offset) VALUES (?, ?)`, id, size); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := c.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version %d (%v), schemaVersion %d", version, err, schemaVersion)
	}
	if all, err := c.Authors(""); err != nil || !reflect.DeepEqual(all, wantAuthors()) {
		t.Fatalf("authors after migration %+v (%v)", all, err)
	}
}
