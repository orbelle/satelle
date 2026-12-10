package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/uipush"
	"github.com/bobmcallan/satelle/internal/wire"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
)

func (s *satelled) key() string {
	s.t.Helper()
	parts, _ := s.ms.ListPartitions(context.Background())
	if len(parts) != 1 {
		s.t.Fatalf("partitions = %d, want 1", len(parts))
	}
	return parts[0].RepoKey
}

func chainClient(t *testing.T, url string) chainpb.ChainClient {
	t.Helper()
	conn, err := grpc.NewClient(strings.TrimPrefix(url, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return chainpb.NewChainClient(conn)
}

func countSnapshots(n *atomic.Int32) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/ingest/snapshot" {
				n.Add(1)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func appendUnpushed(t *testing.T, id string) {
	t.Helper()
	body := "written without a push"
	if _, err := runtimeLedger(t).Append(id, item.KindUpdated, "me", item.Fields{Body: &body}); err != nil {
		t.Fatal(err)
	}
}

func TestItemWriteReachesSatelledOverGRPC(t *testing.T) {
	isolate(t)
	outsideTemp(t)
	var snapshots atomic.Int32
	sd := newSatelledWith(t, countSnapshots(&snapshots))
	ctx := context.Background()

	must(t, "init")
	must(t, "project", "add")
	id := createID(t, "story", "create", "--title", "over grpc", "--criteria", "lands")
	flushUI(ctx)
	must(t, "story", "set", id, "--status", "done")
	flushUI(ctx)

	key := sd.key()
	read, err := chainClient(t, sd.url).Read(ctx, &chainpb.ReadRequest{Project: key, ItemId: id})
	if err != nil {
		t.Fatal(err)
	}
	local, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hashesOf(wire.FromProtos(read.GetEvents())), hashesOf(local); len(want) < 2 || !slices.Equal(got, want) {
		t.Fatalf("Chain.Read = %v, want the ledger's %v", got, want)
	}
	if row, err := sd.ms.GetItem(ctx, key, "story", id); err != nil || !strings.Contains(row, `"status":"done"`) {
		t.Fatalf("story row = %q (%v), want status done", row, err)
	}
	if page := sd.get("/r/" + sd.slug() + "/story/" + id); !strings.Contains(page, "over grpc") || !strings.Contains(page, "done") {
		t.Errorf("the item page does not show the change:\n%s", page)
	}

	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	before, _, _ := sd.ms.GetPartition(ctx, key)
	posted := snapshots.Load()
	if err := withUISource(r, func(c uipush.Client, src uipush.Source) error { return c.Confirm(ctx, src) }); err != nil {
		t.Fatal(err)
	}
	if n := snapshots.Load() - posted; n != 0 {
		t.Errorf("Confirm after the gRPC write posted %d snapshot(s), want none: the gRPC rows differ from the snapshot rows", n)
	}
	if after, _, _ := sd.ms.GetPartition(ctx, key); after.Seq != before.Seq {
		t.Errorf("Confirm after the gRPC write applied a snapshot: seq %d -> %d", before.Seq, after.Seq)
	}
}

func TestItemInAnAddedWorkflowShowsTerminal(t *testing.T) {
	dir := isolate(t)
	outsideTemp(t)
	sd := newSatelled(t)
	ctx := context.Background()
	must(t, "init")
	must(t, "project", "add")
	wf := filepath.Join(dir, ".satelle", "workflows", "breakglass.toml")
	if err := os.WriteFile(wf, []byte("[states.open]\nstart = true\n[states.closed]\nterminal = true\n[[transition]]\nfrom = [\"open\"]\nto = \"closed\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := createID(t, "story", "create", "--title", "Breakglass done", "--workflow", "breakglass")
	flushUI(ctx)
	must(t, "story", "set", id, "--status", "closed")
	flushUI(ctx)
	row := storyRow(sd.get("/r/"+sd.slug()+"/fragment/stories"), id)
	if row == "" {
		t.Fatal("the item has no row in the stories fragment")
	}
	for _, want := range []string{`data-status="closed"`, `data-workflow="breakglass"`, `data-terminal="1"`, `st-terminal`} {
		if !strings.Contains(row, want) {
			t.Errorf("the added workflow's terminal row lacks %s: %s", want, row)
		}
	}
}

func TestQueueItemCarriesItsFileDefinition(t *testing.T) {
	dir := isolate(t)
	outsideTemp(t)
	sd := newSatelled(t)
	ctx := context.Background()
	must(t, "init")
	must(t, "project", "add")
	file := filepath.Join(dir, ".satelle", "queues", "release.toml")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("title = \"Release\"\n[filter]\nkind = \"story\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "queue", "show", "release")
	flushUI(ctx)
	if err := os.WriteFile(file, []byte("title = \"From the file\"\n[filter]\nkind = \"task\"\n[trigger]\ntask = \"tas_9\"\nmin_size = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	appendUnpushed(t, "que_release")
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	pushItem(r, "que_release")

	payload, err := sd.ms.GetItem(ctx, sd.key(), "queue", "que_release")
	if err != nil {
		t.Fatal(err)
	}
	var row mirror.Item
	if err := json.Unmarshal([]byte(payload), &row); err != nil {
		t.Fatal(err)
	}
	if row.Title != "From the file" || row.Inputs == nil || row.Inputs.Kind != "task" ||
		row.Trigger == nil || row.Trigger.Task != "tas_9" || row.Trigger.MinSize != 2 {
		t.Fatalf("queue row %+v, want the file's title, filter and trigger", row)
	}
}

type recorded struct {
	method, path string
	body         []byte
}

func TestItemWritePostsNoItemIngest(t *testing.T) {
	isolate(t)
	outsideTemp(t)
	var mu sync.Mutex
	var log []recorded
	sd := newSatelledWith(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := recorded{method: r.Method, path: r.URL.Path}
			if strings.HasPrefix(r.URL.Path, "/ingest/") {
				rec.body, _ = io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(rec.body))
			}
			mu.Lock()
			log = append(log, rec)
			mu.Unlock()
			next.ServeHTTP(w, r)
		})
	})
	ctx := context.Background()
	must(t, "init")
	must(t, "project", "add")
	mu.Lock()
	log = nil
	mu.Unlock()

	id := createID(t, "story", "create", "--title", "no ingest", "--criteria", "c")
	flushUI(ctx)
	must(t, "story", "set", id, "--status", "done")
	flushUI(ctx)
	appendUnpushed(t, id)
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	pushItem(r, id)

	mu.Lock()
	seen := slices.Clone(log)
	mu.Unlock()
	snapshots := 0
	for _, rec := range seen {
		if rec.path == "/ingest/change" {
			t.Errorf("an item write posted %s /ingest/change", rec.method)
		}
		if rec.path != "/ingest/snapshot" {
			continue
		}
		snapshots++
		var snap mirror.Snapshot
		if err := json.Unmarshal(rec.body, &snap); err != nil {
			t.Fatal(err)
		}
		if len(snap.Stories)+len(snap.Tasks)+len(snap.Executions)+len(snap.Queues)+len(snap.LedgerEvents)+len(snap.StoryDocs)+len(snap.MergeKinds) != 0 {
			t.Errorf("an item write posted item rows to /ingest/snapshot: %s", rec.body)
		}
	}
	if snapshots == 0 {
		t.Error("the writes posted no views snapshot")
	}
	local, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	read, err := chainClient(t, sd.url).Read(ctx, &chainpb.ReadRequest{Project: sd.key(), ItemId: id})
	if err != nil {
		t.Fatal(err)
	}
	if got := hashesOf(wire.FromProtos(read.GetEvents())); !slices.Equal(got, hashesOf(local)) {
		t.Errorf("satelled's chain %v, want the ledger's %v", got, hashesOf(local))
	}
	if _, err := sd.ms.GetItem(ctx, sd.key(), "story", id); err != nil {
		t.Errorf("the story row is missing: %v", err)
	}
}

func TestItemWrittenWhileSatelledDownReachesItOnNextPush(t *testing.T) {
	isolate(t)
	outsideTemp(t)
	ctx := context.Background()
	t.Setenv("SATELLE_SERVER_ENDPOINT", closedEndpoint(t))
	must(t, "init")
	a := createID(t, "story", "create", "--title", "written while down", "--criteria", "c")
	flushUI(ctx)
	if events, err := runtimeLedger(t).Read(a); err != nil || len(events) == 0 {
		t.Fatalf("the ledger holds %d event(s) for %s (%v)", len(events), a, err)
	}

	sd := newSatelled(t)
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	if err := withUISource(r, func(c uipush.Client, src uipush.Source) error { return c.Seed(ctx, src) }); err != nil {
		t.Fatal(err)
	}
	appendUnpushed(t, a)

	b := createID(t, "story", "create", "--title", "written while up", "--criteria", "c")
	flushUI(ctx)
	heads, err := chainClient(t, sd.url).Heads(ctx, &chainpb.HeadsRequest{Project: sd.key()})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, h := range heads.GetHeads() {
		got[h.GetItemId()] = h.GetHeadHash()
	}
	for _, id := range []string{a, b} {
		want, err := runtimeLedger(t).Head(id)
		if err != nil {
			t.Fatal(err)
		}
		if got[id] != want {
			t.Errorf("satelled's head of %s = %q, want the ledger's %q", id, got[id], want)
		}
	}
}
