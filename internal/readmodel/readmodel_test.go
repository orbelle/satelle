package readmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/wire"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/localpb"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

const token = "tok"

type harness struct {
	t       *testing.T
	fake    *fakeserver.Server
	creds   hosted.FileStore
	store   *mirror.Store
	rep     *Replica
	client  localpb.ReadServiceClient
	ingest  http.Handler
	project *satellepb.Project

	mu   sync.Mutex
	logs []string
}

func newHarness(t *testing.T, signedIn bool) *harness {
	t.Helper()
	t.Setenv("SATELLE_HOME", t.TempDir())
	h := &harness{t: t, fake: fakeserver.Start(t, token), creds: hosted.FileStore{Path: filepath.Join(t.TempDir(), "credentials.toml")}}
	if err := h.creds.Save(hosted.Credential{ServerURL: hosted.Normalize(h.fake.URL), AccessToken: token, RefreshToken: "r", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	c := h.dev()
	p, err := c.Projects.CreateProject(context.Background(), &satellepb.CreateProjectRequest{Slug: "far", Name: "Far away"})
	if err != nil {
		t.Fatal(err)
	}
	h.project = p
	if !signedIn {
		if err := h.creds.Delete(h.fake.URL); err != nil {
			t.Fatal(err)
		}
	}
	store, err := mirror.Open(filepath.Join(t.TempDir(), "mirror.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	h.store = store
	mux := http.NewServeMux()
	(&mirror.IngestHandler{Store: store}).Mount(mux)
	h.ingest = mux
	h.rep = &Replica{Store: store, Creds: h.creds, Server: h.fake.URL, Log: h.log}
	return h
}

func (h *harness) start() {
	t := h.t
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.rep.Run(ctx) }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := NewGRPCServer(&Service{Store: h.store, Replica: h.rep})
	go func() { _ = g.Serve(ln) }()
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); g.Stop(); cancel(); <-done })
	h.client = localpb.NewReadServiceClient(conn)
}

func (h *harness) dev() *hosted.Client {
	c, err := hosted.Dial(h.fake.URL, hosted.FileStore{Path: h.creds.Path}, hosted.Options{})
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = c.Close() })
	return c
}

func (h *harness) log(format string, args ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.logs = append(h.logs, fmt.Sprintf(format, args...))
}

func (h *harness) logged(sub string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, l := range h.logs {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

func (h *harness) waitFor(what string, within time.Duration, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("%s: not within %s", what, within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (h *harness) stories(ref string) *localpb.RowsResponse {
	h.t.Helper()
	resp, err := h.client.ListStories(context.Background(), &localpb.ProjectRequest{Project: ref})
	if err != nil {
		h.t.Fatal(err)
	}
	return resp
}

func (h *harness) waitConnected() {
	h.t.Helper()
	h.waitFor("replica connected", 10*time.Second, func() bool {
		resp, err := h.client.ListStories(context.Background(), &localpb.ProjectRequest{Project: h.project.GetId()})
		return err == nil && !resp.GetMirror().GetMayBeStale()
	})
}

func (h *harness) devKey() string {
	return mirror.ReadModelKey(hosted.Normalize(h.fake.URL), h.project.GetId())
}

func goroutinesIn(frame string) []string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var found []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, frame) {
			found = append(found, g)
		}
	}
	return found
}

func TestRunJoinsFollowGoroutines(t *testing.T) {
	h := newHarness(t, true)
	h.rep.init()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); h.rep.Run(ctx) }()
	h.waitFor("follow connected", 10*time.Second, func() bool {
		h.rep.mu.Lock()
		defer h.rep.mu.Unlock()
		return h.rep.states[h.devKey()].connected
	})
	const follow = "internal/readmodel.(*Replica).follow"
	if len(goroutinesIn(follow)) == 0 {
		t.Fatal("no follow goroutine while the replica is connected")
	}
	cancel()
	<-done
	if left := goroutinesIn(follow); len(left) > 0 {
		t.Fatalf("follow goroutine still running after Replica.Run returned:\n%s", strings.Join(left, "\n\n"))
	}
}

func decodeRows[T any](t *testing.T, rows [][]byte) []T {
	t.Helper()
	out := make([]T, len(rows))
	for i, r := range rows {
		if err := json.Unmarshal(r, &out[i]); err != nil {
			t.Fatalf("row %s: %v", r, err)
		}
	}
	return out
}

func TestReadServiceServesProjectWithoutCheckout(t *testing.T) {
	h := newHarness(t, true)
	slug := h.project.GetSlug()
	story := h.fake.SeedItem(slug, map[string]any{"kind": "story", "title": "From afar"})
	h.fake.SeedEvent(slug, story, item.KindRequestOpened, "ada", item.RequestOpened{Request: "req_1", Class: "loose", Body: "q1"})
	h.fake.SeedEvent(slug, story, item.KindRequestNoted, "ada", item.RequestNoted{Request: "req_1", Body: "a note"})
	h.fake.SeedEvent(slug, story, item.KindRequestOpened, "ada", item.RequestOpened{Request: "req_2", Class: "loose", Body: "q2"})
	h.fake.SeedEvent(slug, story, item.KindRequestAnswered, "ada", item.RequestAnswered{Request: "req_2", Option: "a"})
	h.fake.SeedEvent(slug, story, item.KindRequestOpened, "ada", item.RequestOpened{Request: "req_3", Class: "loose", Body: "q3"})
	h.fake.SeedEvent(slug, story, item.KindRequestWithdrawn, "ada", item.RequestWithdrawn{Request: "req_3"})
	h.start()
	h.waitConnected()
	ctx := context.Background()

	chain := wire.FromProtos(h.fake.Events(slug, story))
	folded, err := item.Fold(chain)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{h.project.GetId(), slug} {
		rows := decodeRows[mirror.Item](t, h.stories(ref).GetRows())
		want := mirror.RowOf(folded)
		if len(rows) != 1 || !rows[0].CreatedAt.Equal(want.CreatedAt) || !rows[0].UpdatedAt.Equal(want.UpdatedAt) {
			t.Fatalf("ListStories(%s) = %+v, want [%+v]", ref, rows, want)
		}
		rows[0].CreatedAt, rows[0].UpdatedAt, want.CreatedAt, want.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		gotJSON, _ := json.Marshal(rows[0])
		wantJSON, _ := json.Marshal(want)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Fatalf("story row %s, want %s", gotJSON, wantJSON)
		}
	}

	all, err := h.client.ListRequests(ctx, &localpb.ListRequestsRequest{Project: slug})
	if err != nil {
		t.Fatal(err)
	}
	reqs := decodeRows[item.Request](t, all.GetRows())
	statuses := map[string]string{}
	for _, r := range reqs {
		statuses[r.ID] = r.Status
		if r.ItemTitle != "From afar" {
			t.Errorf("request %s item_title %q", r.ID, r.ItemTitle)
		}
	}
	if len(reqs) != 3 || statuses["req_1"] != item.RequestStatusOpen || statuses["req_2"] != item.RequestStatusAnswered || statuses["req_3"] != item.RequestStatusWithdrawn {
		t.Fatalf("ListRequests statuses %v (%d rows)", statuses, len(reqs))
	}
	open, err := h.client.ListRequests(ctx, &localpb.ListRequestsRequest{Project: slug, Open: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeRows[item.Request](t, open.GetRows()); len(got) != 1 || got[0].ID != "req_1" {
		t.Fatalf("ListRequests open = %+v, want only req_1", got)
	}

	one, err := h.client.GetRequest(ctx, &localpb.GetRequestRequest{Project: slug, Id: "req_1"})
	if err != nil {
		t.Fatal(err)
	}
	var detail item.RequestDetail
	if err := json.Unmarshal(one.GetRow(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ID != "req_1" || len(detail.Notes) != 1 || detail.Notes[0].Body != "a note" {
		t.Fatalf("GetRequest = %+v", detail)
	}
	if _, err := h.client.GetRequest(ctx, &localpb.GetRequestRequest{Project: slug, Id: "req_x"}); status.Code(err) != codes.NotFound {
		t.Errorf("GetRequest of an unknown request: %v", err)
	}

	evs, err := h.client.ListItemEvents(ctx, &localpb.ItemRequest{Project: slug, Item: story})
	if err != nil {
		t.Fatal(err)
	}
	events := decodeRows[mirror.Event](t, evs.GetRows())
	if len(events) != len(chain) {
		t.Fatalf("ListItemEvents: %d events, want %d", len(events), len(chain))
	}
	for i, e := range events {
		if e.Hash != chain[i].Hash || e.Kind != chain[i].Kind || e.Prev != chain[i].Prev {
			t.Errorf("event %d = %+v, want hash %s kind %s", i, e, chain[i].Hash, chain[i].Kind)
		}
	}
	if evs.GetMirror().GetMayBeStale() || evs.GetMirror().GetLastSync() == nil {
		t.Errorf("a connected read's mirror: %+v", evs.GetMirror())
	}
	if _, err := h.client.ListStories(ctx, &localpb.ProjectRequest{Project: "nope"}); status.Code(err) != codes.NotFound {
		t.Errorf("an unknown project: %v", err)
	}
	projects, err := h.client.ListProjects(ctx, &localpb.ListProjectsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(projects.GetProjects()) != 1 || projects.GetProjects()[0].GetSlug() != slug {
		t.Errorf("ListProjects = %+v", projects.GetProjects())
	}
}

func TestReadServiceRefusesNonLoopback(t *testing.T) {
	handler := func(context.Context, any) (any, error) { return "ok", nil }
	remote := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 5000}})
	if _, err := UnaryLoopbackOnly(remote, nil, &grpc.UnaryServerInfo{}, handler); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a non-loopback peer: %v, want PERMISSION_DENIED", err)
	}
	if _, err := UnaryLoopbackOnly(context.Background(), nil, &grpc.UnaryServerInfo{}, handler); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("no peer: %v, want PERMISSION_DENIED", err)
	}
	local := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 5000}})
	if got, err := UnaryLoopbackOnly(local, nil, &grpc.UnaryServerInfo{}, handler); err != nil || got != "ok" {
		t.Fatalf("a loopback peer: %v %v", got, err)
	}
}

func (h *harness) pushBoard(from, repoKey string, columns []mirror.BoardColumn) {
	h.t.Helper()
	board, _ := json.Marshal(mirror.Board{Columns: columns})
	ident, _ := json.Marshal(mirror.IdentityMeta{ProjectName: repoKey, Hosted: &mirror.HostedMeta{Server: h.fake.URL, Project: h.project.GetId()}})
	snap := mirror.Snapshot{RepoKey: repoKey, Slug: repoKey, Identity: ident, Board: board}
	body, _ := json.Marshal(snap)
	req := httptest.NewRequest(http.MethodPost, "/ingest/snapshot", bytes.NewReader(body))
	req.RemoteAddr = from
	rec := httptest.NewRecorder()
	h.ingest.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("snapshot from %s: %d %s", from, rec.Code, rec.Body)
	}
}

func (h *harness) board() *localpb.BoardResponse {
	h.t.Helper()
	resp, err := h.client.GetBoard(context.Background(), &localpb.ProjectRequest{Project: h.project.GetSlug()})
	if err != nil {
		h.t.Fatal(err)
	}
	return resp
}

func boardIDs(t *testing.T, resp *localpb.BoardResponse) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, c := range resp.GetColumns() {
		ids := []string{}
		for _, r := range decodeRows[mirror.Item](t, c.GetStories()) {
			ids = append(ids, r.ID)
		}
		out[c.GetName()] = ids
	}
	return out
}

func boardFixture(t *testing.T) (*harness, string, string) {
	h := newHarness(t, true)
	a := h.fake.SeedItem(h.project.GetSlug(), map[string]any{"kind": "story", "title": "A"})
	b := h.fake.SeedItem(h.project.GetSlug(), map[string]any{"kind": "story", "title": "B"})
	h.start()
	h.waitConnected()
	return h, a, b
}

func TestGetBoardFromLoopbackCheckout(t *testing.T) {
	h, a, b := boardFixture(t)
	before := time.Now()
	h.pushBoard("127.0.0.1:5", "rk-local", []mirror.BoardColumn{{Name: "plan", Stories: []string{b}}, {Name: "done", Stories: []string{a}}})
	resp := h.board()
	if !resp.GetAvailable() || len(resp.GetColumns()) != 2 || resp.GetColumns()[0].GetName() != "plan" || resp.GetColumns()[1].GetName() != "done" {
		t.Fatalf("GetBoard = %+v", resp)
	}
	stored, _ := h.store.GetItem(context.Background(), h.devKey(), "story", b)
	if got := string(resp.GetColumns()[0].GetStories()[0]); got != stored {
		t.Errorf("board row %s, want the read model's row %s", got, stored)
	}
	if ids := boardIDs(t, resp); ids["done"][0] != a {
		t.Errorf("done column %v", ids["done"])
	}
	if at := resp.GetAsOf().AsTime(); at.Before(before.Add(-time.Second)) || at.After(time.Now()) {
		t.Errorf("as_of %s, want the push's ingest time", at)
	}
}

func TestGetBoardIgnoresNonLoopbackSnapshot(t *testing.T) {
	h, a, b := boardFixture(t)
	h.pushBoard("192.0.2.1:5", "rk-remote", []mirror.BoardColumn{{Name: "remote", Stories: []string{a}}})
	if resp := h.board(); resp.GetAvailable() || len(resp.GetColumns()) != 0 {
		t.Fatalf("GetBoard from a remote snapshot alone = %+v", resp)
	}
	h.pushBoard("127.0.0.1:5", "rk-local", []mirror.BoardColumn{{Name: "local", Stories: []string{b}}})
	time.Sleep(10 * time.Millisecond)
	h.pushBoard("192.0.2.1:5", "rk-remote", []mirror.BoardColumn{{Name: "remote-newer", Stories: []string{a}}})
	if resp := h.board(); !resp.GetAvailable() || resp.GetColumns()[0].GetName() != "local" {
		t.Fatalf("GetBoard with a newer remote snapshot = %+v, want the loopback board", resp)
	}
	h.pushBoard("192.0.2.1:5", "rk-local", []mirror.BoardColumn{{Name: "remote-on-local", Stories: []string{a}}})
	if resp := h.board(); resp.GetAvailable() || len(resp.GetColumns()) != 0 {
		t.Fatalf("GetBoard after a remote write to the loopback partition = %+v", resp)
	}
}

func TestGetBoardDropsIdsNotInMirror(t *testing.T) {
	h, a, _ := boardFixture(t)
	h.pushBoard("127.0.0.1:5", "rk-local", []mirror.BoardColumn{{Name: "plan", Stories: []string{"sto_injected", a}}})
	ids := boardIDs(t, h.board())
	if len(ids["plan"]) != 1 || ids["plan"][0] != a {
		t.Fatalf("plan column %v, want only %s", ids["plan"], a)
	}
}

func TestGetBoardWithoutCheckoutSaysWhy(t *testing.T) {
	h, _, _ := boardFixture(t)
	resp := h.board()
	if resp.GetAvailable() || len(resp.GetColumns()) != 0 {
		t.Fatalf("GetBoard with no checkout = %+v", resp)
	}
	for _, want := range []string{".satelle configuration", "[board] phases", "satelle.dev does not carry"} {
		if !strings.Contains(resp.GetUnavailableReason(), want) {
			t.Errorf("reason %q lacks %q", resp.GetUnavailableReason(), want)
		}
	}
	if resp.GetMirror() == nil {
		t.Error("GetBoard carries no mirror state")
	}
}

func (h *harness) appendEvent(itemID, kind string, payload any) ledger.Event {
	h.t.Helper()
	return h.appendEvents(itemID, kind, payload)[0]
}

func (h *harness) appendEvents(itemID, kind string, payloads ...any) []ledger.Event {
	h.t.Helper()
	c := h.dev()
	chain := h.fake.Events(h.project.GetSlug(), itemID)
	head := chain[len(chain)-1].GetHash()
	prev := head
	var events []ledger.Event
	for i, payload := range payloads {
		raw, _ := json.Marshal(payload)
		e := ledger.Event{ID: fmt.Sprintf("evt_%d_%d", time.Now().UnixNano(), i), Item: itemID, Kind: kind, At: time.Now().UTC(), Actor: "bob", Payload: raw, Prev: prev}
		var err error
		if e.Hash, err = ledger.HashOf(e); err != nil {
			h.t.Fatal(err)
		}
		prev = e.Hash
		events = append(events, e)
	}
	if _, err := c.Chain.Append(context.Background(), &chainpb.AppendRequest{Project: h.project.GetId(), ItemId: itemID, PrevHash: head, Events: wire.ToProtos(events)}); err != nil {
		h.t.Fatal(err)
	}
	return events
}

func TestReadIncludesStreamedEventWithin2s(t *testing.T) {
	h := newHarness(t, true)
	story := h.fake.SeedItem(h.project.GetSlug(), map[string]any{"kind": "story", "title": "Before"})
	h.start()
	h.waitConnected()
	arrived, release := h.fake.HoldStream()
	defer release()
	e := h.appendEvent(story, item.KindUpdated, map[string]any{"title": "After"})
	readHas := func() bool {
		evs, err := h.client.ListItemEvents(context.Background(), &localpb.ItemRequest{Project: h.project.GetId(), Item: story})
		if err != nil {
			return false
		}
		rows := decodeRows[mirror.Event](t, evs.GetRows())
		if len(rows) == 0 || rows[len(rows)-1].Hash != e.Hash {
			return false
		}
		stories := decodeRows[mirror.Item](t, h.stories(h.project.GetId()).GetRows())
		return len(stories) == 1 && stories[0].Title == "After"
	}
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		t.Fatal("the streamed event never reached the fake server's stream")
	}
	time.Sleep(2*time.Second + 500*time.Millisecond)
	if readHas() {
		t.Fatal("the read included the event while satelle.dev still held it")
	}
	release()
	h.waitFor("the streamed event and the updated title", 30*time.Second, readHas)
}

func TestWatchNotifiesOncePerBurst(t *testing.T) {
	h := newHarness(t, true)
	story := h.fake.SeedItem(h.project.GetSlug(), map[string]any{"kind": "story", "title": "Burst"})
	h.start()
	h.waitConnected()
	time.Sleep(2 * BurstMax)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := h.client.Watch(ctx, &localpb.WatchRequest{Projects: []string{h.project.GetSlug()}})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan *localpb.WatchResponse, 64)
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				close(got)
				return
			}
			got <- resp
		}
	}()
	h.waitFor("the watch subscribed", 5*time.Second, func() bool {
		h.rep.notify.mu.Lock()
		defer h.rep.notify.mu.Unlock()
		return len(h.rep.notify.subs) == 1
	})
	count := func(within time.Duration) int {
		n := 0
		deadline := time.After(within)
		for {
			select {
			case resp, ok := <-got:
				if !ok {
					t.Fatal("watch ended")
				}
				if resp.GetProject() != h.project.GetId() {
					t.Errorf("notification for %q", resp.GetProject())
				}
				n++
			case <-deadline:
				return n
			}
		}
	}
	var burst []any
	for i := range 5 {
		burst = append(burst, map[string]any{"title": fmt.Sprintf("t%d", i)})
	}
	h.appendEvents(story, item.KindUpdated, burst...)
	if n := count(5 * time.Second); n != 1 {
		t.Fatalf("a burst of 5 events gave %d notifications within 5 s, want 1", n)
	}
	if n := count(500 * time.Millisecond); n != 0 {
		t.Fatalf("%d more notifications after the burst, want 0", n)
	}
	h.appendEvent(story, item.KindUpdated, map[string]any{"title": "one more"})
	if n := count(5 * time.Second); n != 1 {
		t.Fatalf("one more event gave %d notifications, want 1", n)
	}
}

type stubChain struct {
	chainpb.ChainClient
	events []*chainpb.Event
}

func (s stubChain) Read(context.Context, *chainpb.ReadRequest, ...grpc.CallOption) (*chainpb.ReadResponse, error) {
	return &chainpb.ReadResponse{Events: s.events}, nil
}

func TestStreamedEventThatDoesNotVerifyIsNotStored(t *testing.T) {
	h := newHarness(t, true)
	story := h.fake.SeedItem(h.project.GetSlug(), map[string]any{"kind": "story", "title": "Good"})
	h.start()
	h.waitConnected()
	ctx := context.Background()
	key := h.devKey()
	stored, err := storedChain(ctx, h.store, key, story)
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored chain %v %v", stored, err)
	}
	bad := ledger.Event{ID: "evt_bad", Item: story, Kind: item.KindUpdated, At: time.Now().UTC(), Actor: "eve", Payload: json.RawMessage(`{"title":"Forged"}`), Prev: stored[0].Hash, Hash: strings.Repeat("0", 64)}
	forged := stubChain{events: wire.ToProtos([]ledger.Event{stored[0], bad})}
	if err := h.rep.syncItem(ctx, forged, key, h.project.GetId(), story, []ledger.Event{bad}); err != nil {
		t.Fatal(err)
	}
	after, _ := storedChain(ctx, h.store, key, story)
	if len(after) != 1 || after[0].Hash != stored[0].Hash {
		t.Fatalf("stored chain after a forged event: %+v", after)
	}
	if rows := decodeRows[mirror.Item](t, h.stories(h.project.GetId()).GetRows()); rows[0].Title != "Good" {
		t.Fatalf("story title %q after a forged event", rows[0].Title)
	}
	if !h.logged("chain does not verify; kept as stored") {
		t.Fatalf("no log line for the forged chain: %v", h.logs)
	}
}

func TestReadWhenServerUnreachableSaysStale(t *testing.T) {
	beat, probe := mirror.FollowBeat, mirror.FollowProbeTimeout
	mirror.FollowBeat, mirror.FollowProbeTimeout = 100*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { mirror.FollowBeat, mirror.FollowProbeTimeout = beat, probe })
	h := newHarness(t, true)
	h.fake.SeedItem(h.project.GetSlug(), map[string]any{"kind": "story", "title": "Kept"})
	h.start()
	h.waitConnected()
	downAt := time.Now()
	h.fake.SetDown(true)
	var stale *localpb.RowsResponse
	h.waitFor("the mirror says it may be stale", 5*time.Second, func() bool {
		stale = h.stories(h.project.GetId())
		return stale.GetMirror().GetMayBeStale()
	})
	if len(stale.GetRows()) != 1 {
		t.Fatalf("an unreachable read returned %d rows, want the mirror as it stands", len(stale.GetRows()))
	}
	m := stale.GetMirror()
	if !strings.Contains(m.GetReason(), "unreachable") || m.GetLastSync() == nil {
		t.Fatalf("stale mirror %+v", m)
	}
	last := m.GetLastSync().AsTime()
	if last.After(downAt.Add(mirror.FollowBeat)) {
		t.Fatalf("last_sync %s is after satelle.dev went down at %s", last, downAt)
	}
	time.Sleep(3 * mirror.FollowBeat)
	if again := h.stories(h.project.GetId()).GetMirror(); !again.GetMayBeStale() || !again.GetLastSync().AsTime().Equal(last) {
		t.Fatalf("while down the mirror changed: %+v, want last_sync %s", again, last)
	}
	h.fake.SetDown(false)
	h.waitFor("the mirror is fresh again", 10*time.Second, func() bool {
		m := h.stories(h.project.GetId()).GetMirror()
		return !m.GetMayBeStale() && m.GetLastSync().AsTime().After(last)
	})
}

func TestReadWhenNotSignedInSaysStale(t *testing.T) {
	h := newHarness(t, false)
	key := h.devKey()
	ctx := context.Background()
	if err := h.store.TouchDevPartition(ctx, key, mirror.ProjectMeta{ID: h.project.GetId(), Slug: h.project.GetSlug(), Server: hosted.Normalize(h.fake.URL)}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.ApplyChain(ctx, key, "sto_1", "story", mirror.ItemRow{ID: "sto_1", Payload: `{"id":"sto_1","title":"stored"}`}, nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.start()
	want := "not signed in to " + hosted.Normalize(h.fake.URL)
	h.waitFor("the not-signed-in reason", 5*time.Second, func() bool {
		return h.stories(h.project.GetSlug()).GetMirror().GetReason() == want
	})
	resp := h.stories(h.project.GetSlug())
	if !resp.GetMirror().GetMayBeStale() || len(resp.GetRows()) != 1 {
		t.Fatalf("read while not signed in = %+v", resp)
	}
	if !strings.Contains(h.rep.Overall().GetReason(), "not signed in") {
		t.Errorf("ListProjects mirror %+v", h.rep.Overall())
	}
}

func TestNotifierHoldsBurstWhileApplying(t *testing.T) {
	n := newNotifier(func(p string) *localpb.WatchResponse { return &localpb.WatchResponse{Project: p} })
	w := n.subscribe(nil)
	defer n.unsubscribe(w)
	release := n.Hold("p")
	n.Changed("p")
	time.Sleep(2 * BurstQuiet)
	n.Changed("p")
	select {
	case <-w.ch:
		t.Fatal("notified while an apply was in flight and before BurstMax")
	case <-time.After(BurstQuiet / 2):
	}
	release()
	select {
	case <-w.ch:
	case <-time.After(BurstMax):
		t.Fatal("no notification after the apply ended")
	}
	select {
	case <-w.ch:
		t.Fatal("a second notification for one burst")
	case <-time.After(2 * BurstQuiet):
	}
}

func TestNotifierHoldStillFiresAtBurstMax(t *testing.T) {
	n := newNotifier(func(p string) *localpb.WatchResponse { return &localpb.WatchResponse{Project: p} })
	w := n.subscribe(nil)
	defer n.unsubscribe(w)
	release := n.Hold("p")
	defer release()
	start := time.Now()
	n.Changed("p")
	select {
	case <-w.ch:
		if d := time.Since(start); d < BurstMax-50*time.Millisecond {
			t.Fatalf("notified after %s while held, want about %s", d, BurstMax)
		}
	case <-time.After(3 * BurstMax):
		t.Fatal("a held burst never notified")
	}
}
