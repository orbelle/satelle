package localchain_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/localchain"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/readmodel"
	"github.com/bobmcallan/satelle/internal/web"
	"github.com/bobmcallan/satelle/internal/wire"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const (
	key  = "rk-local"
	slug = "proj"
)

var ctx = context.Background()

type harness struct {
	t      *testing.T
	store  *mirror.Store
	url    string
	chain  chainpb.ChainClient
	items  satellepb.ItemServiceClient
	atts   satellepb.AttachmentServiceClient
	mu     sync.Mutex
	topics []string
}

func h2c(handler http.Handler) *httptest.Server {
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	return srv
}

func dial(t *testing.T, url string) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(strings.TrimPrefix(url, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func start(t *testing.T, wrap func(http.Handler) http.Handler) *harness {
	t.Helper()
	ms, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	h := &harness{t: t, store: ms}
	g := readmodel.NewGRPCServer(&readmodel.Service{Store: ms})
	localchain.Register(g, &localchain.Service{Store: ms, OnChange: func(topic string) {
		h.mu.Lock()
		h.topics = append(h.topics, topic)
		h.mu.Unlock()
	}})
	var handler http.Handler = localchain.Dispatch(g, web.NewMirrorHooks(ms, "inst", nil).Handler)
	if wrap != nil {
		handler = wrap(handler)
	}
	srv := h2c(handler)
	t.Cleanup(srv.Close)
	t.Cleanup(g.Stop)
	h.url = srv.URL
	conn := dial(t, srv.URL)
	h.chain, h.items, h.atts = chainpb.NewChainClient(conn), satellepb.NewItemServiceClient(conn), satellepb.NewAttachmentServiceClient(conn)
	return h
}

func (h *harness) seed() {
	h.t.Helper()
	now := time.Now()
	if _, err := h.store.TouchPush(ctx, key, slug, now, true); err != nil {
		h.t.Fatal(err)
	}
	if err := h.store.ApplySnapshot(ctx, key, []mirror.KindRows{{Kind: "story"}, {Kind: mirror.KindLedgerEvent}}, nil, now, true); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) takeTopics() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.topics
	h.topics = nil
	return out
}

func (h *harness) get(path string) string {
	h.t.Helper()
	resp, err := http.Get(h.url + path)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func events(t *testing.T, itemID, prev string, at time.Time, kinds ...any) []ledger.Event {
	t.Helper()
	var out []ledger.Event
	for i := 0; i < len(kinds); i += 2 {
		payload, err := json.Marshal(kinds[i+1])
		if err != nil {
			t.Fatal(err)
		}
		e, err := ledger.Relink(ledger.Event{
			ID: itemID + "-" + hex.EncodeToString([]byte{byte(i), byte(at.Unix())}), Item: itemID, Kind: kinds[i].(string),
			At: at.Add(time.Duration(i) * time.Second).UTC(), Actor: "ada", Payload: payload,
		}, prev)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
		prev = e.Hash
	}
	return out
}

func created(title, status string) item.Fields {
	kind := "story"
	return item.Fields{Kind: &kind, Title: &title, Status: &status}
}

func hashes(es []ledger.Event) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Hash)
	}
	return out
}

func (h *harness) appendChain(itemID, prev string, es []ledger.Event) (*chainpb.AppendResponse, error) {
	return h.chain.Append(ctx, &chainpb.AppendRequest{Project: key, ItemId: itemID, PrevHash: prev, Events: wire.ToProtos(es)})
}

func code(err error) codes.Code { return status.Code(err) }

func TestAppendReadAndHeads(t *testing.T) {
	h := start(t, nil)
	h.seed()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	first := events(t, "sto_a", "", at, item.KindCreated, created("first story", "backlog"), item.KindUpdated, map[string]string{"t": "x"})
	resp, err := h.appendChain("sto_a", "", first)
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetHeadHash() != first[1].Hash || len(resp.GetAppended()) != 2 || resp.GetAppended()[1].GetSeq() != 2 {
		t.Fatalf("append = %v", resp)
	}
	read, err := h.chain.Read(ctx, &chainpb.ReadRequest{Project: key, ItemId: "sto_a"})
	if err != nil {
		t.Fatal(err)
	}
	if got := hashes(wire.FromProtos(read.GetEvents())); !slices.Equal(got, hashes(first)) {
		t.Fatalf("read = %v, want %v", got, hashes(first))
	}
	tail, err := h.chain.Read(ctx, &chainpb.ReadRequest{Project: key, ItemId: "sto_a", AfterHash: first[0].Hash})
	if err != nil || len(tail.GetEvents()) != 1 || tail.GetEvents()[0].GetSeq() != 2 {
		t.Fatalf("read after the first event = %v, %v", tail, err)
	}
	if _, err := h.chain.Read(ctx, &chainpb.ReadRequest{Project: key, ItemId: "sto_none"}); code(err) != codes.NotFound {
		t.Fatalf("read of an unknown item: %v, want NotFound", err)
	}
	if _, err := h.chain.Read(ctx, &chainpb.ReadRequest{Project: key, ItemId: "sto_a", AfterHash: "nope"}); code(err) != codes.NotFound {
		t.Fatalf("read after an unknown hash: %v, want NotFound", err)
	}
	second := events(t, "sto_b", "", at, item.KindCreated, created("second", "backlog"))
	if _, err := h.appendChain("sto_b", "", second); err != nil {
		t.Fatal(err)
	}
	heads, err := h.chain.Heads(ctx, &chainpb.HeadsRequest{Project: key, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(heads.GetHeads()) != 1 || heads.GetHeads()[0].GetItemId() != "sto_a" || heads.GetHeads()[0].GetSeq() != 2 || heads.GetHeads()[0].GetHeadHash() != first[1].Hash {
		t.Fatalf("first heads page = %v", heads)
	}
	next, err := h.chain.Heads(ctx, &chainpb.HeadsRequest{Project: key, PageSize: 1, PageToken: heads.GetNextPageToken()})
	if err != nil {
		t.Fatal(err)
	}
	if len(next.GetHeads()) != 1 || next.GetHeads()[0].GetItemId() != "sto_b" || next.GetNextPageToken() != "" {
		t.Fatalf("second heads page = %v", next)
	}
}

func TestAppendRefusals(t *testing.T) {
	h := start(t, nil)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	chain := events(t, "sto_a", "", at, item.KindCreated, created("story", "backlog"), item.KindUpdated, map[string]string{"t": "x"})
	_, err := h.appendChain("sto_a", "", chain[:1])
	if code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), mirror.CodePartitionUnknown+": partition "+key+" has no full snapshot; post one") {
		t.Fatalf("append to an unseeded partition: %v", err)
	}
	if _, err := h.chain.Heads(ctx, &chainpb.HeadsRequest{Project: key}); code(err) != codes.FailedPrecondition {
		t.Fatalf("heads of an unseeded partition: %v", err)
	}
	h.seed()
	if _, err := h.appendChain("sto_a", "", chain[:1]); err != nil {
		t.Fatal(err)
	}
	_, err = h.appendChain("sto_a", "", chain[1:])
	st := status.Convert(err)
	if st.Code() != codes.FailedPrecondition {
		t.Fatalf("append on a stale head: %v", err)
	}
	var stale *chainpb.StaleHead
	for _, d := range st.Details() {
		if s, ok := d.(*chainpb.StaleHead); ok {
			stale = s
		}
	}
	if stale == nil || stale.GetHeadHash() != chain[0].Hash || stale.GetMissingCount() != 1 || stale.GetMissing()[0].GetSeq() != 1 {
		t.Fatalf("stale head detail = %v", stale)
	}
	tampered := append([]ledger.Event(nil), chain[1:]...)
	tampered[0].Actor = "mallory"
	if _, err := h.appendChain("sto_a", chain[0].Hash, tampered); code(err) != codes.InvalidArgument {
		t.Fatalf("append of a tampered event: %v, want InvalidArgument", err)
	}
	if _, err := h.chain.Append(ctx, &chainpb.AppendRequest{Project: mirror.ReadModelKey("https://satelle.dev", "prj_1"), ItemId: "sto_a", Events: wire.ToProtos(chain[:1])}); code(err) != codes.PermissionDenied {
		t.Fatalf("append to a read-model partition: %v, want PermissionDenied", err)
	}
	if _, err := h.chain.Append(ctx, &chainpb.AppendRequest{ItemId: "sto_a", Events: wire.ToProtos(chain[:1])}); code(err) != codes.InvalidArgument {
		t.Fatalf("append with no project: %v, want InvalidArgument", err)
	}
}

func TestAttachmentsAndItemsReachTheItemPage(t *testing.T) {
	h := start(t, nil)
	h.seed()
	h.takeTopics()
	body := []byte("# plan\nship it\n")
	sum := sha256.Sum256(body)
	sha := hex.EncodeToString(sum[:])
	put, err := h.atts.PutAttachment(ctx, &satellepb.PutAttachmentRequest{Attachment: &satellepb.Attachment{
		Project: key, ItemId: "sto_a", Name: "plan.md", Sha256: sha, MediaType: "text/markdown", Body: body,
	}})
	if err != nil || !put.GetCreated() || put.GetSha256() != sha {
		t.Fatalf("put attachment = %v, %v", put, err)
	}
	again, err := h.atts.PutAttachment(ctx, &satellepb.PutAttachmentRequest{Attachment: &satellepb.Attachment{Project: key, ItemId: "sto_a", Name: "plan.md", Body: body}})
	if err != nil || again.GetCreated() {
		t.Fatalf("the same body twice = %v, %v, want one write", again, err)
	}
	if _, err := h.atts.PutAttachment(ctx, &satellepb.PutAttachmentRequest{Attachment: &satellepb.Attachment{Project: key, ItemId: "sto_a", Name: "x", Sha256: "00", Body: body}}); code(err) != codes.InvalidArgument {
		t.Fatalf("a body that does not match its sha256: %v", err)
	}
	got, err := h.atts.GetAttachment(ctx, &satellepb.GetAttachmentRequest{Project: key, ItemId: "sto_a", Name: "plan.md"})
	if err != nil || string(got.GetBody()) != string(body) {
		t.Fatalf("get attachment = %v, %v", got, err)
	}
	list, err := h.atts.ListAttachmentChanges(ctx, &satellepb.ListAttachmentChangesRequest{Project: key, PageSize: 1})
	if err != nil || len(list.GetAttachments()) != 1 || list.GetAttachments()[0].GetSha256() != sha || len(list.GetAttachments()[0].GetBody()) != 0 || list.GetNextToken() == "" {
		t.Fatalf("first attachment page = %v, %v", list, err)
	}
	rest, err := h.atts.ListAttachmentChanges(ctx, &satellepb.ListAttachmentChangesRequest{Project: key, SinceToken: list.GetNextToken(), PageSize: 1})
	if err != nil || len(rest.GetAttachments()) != 0 || rest.GetNextToken() != "" {
		t.Fatalf("page past the end = %v, %v", rest, err)
	}

	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	chain := events(t, "sto_a", "", at,
		item.KindCreated, created("gRPC fed story", "backlog"),
		item.KindAttachmentAdd, item.Attachment{Name: "plan.md", SHA256: sha, Size: int64(len(body)), MediaType: "text/markdown"})
	if _, err := h.appendChain("sto_a", "", chain); err != nil {
		t.Fatal(err)
	}
	doc, err := h.store.GetItem(ctx, key, "story_doc", "sto_a/plan.md")
	if err != nil {
		t.Fatal(err)
	}
	var row mirror.Attachment
	if err := json.Unmarshal([]byte(doc), &row); err != nil || row.Body != string(body) || row.BodyOmitted {
		t.Fatalf("story_doc row = %s, %v", doc, err)
	}

	it, err := item.Fold(chain)
	if err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(it)
	stored, err := h.items.PutItems(ctx, &satellepb.PutItemsRequest{Project: key, Items: []*satellepb.Item{{Id: it.ID, Record: record}}})
	if err != nil || stored.GetStored() != 1 {
		t.Fatalf("put items = %v, %v", stored, err)
	}
	if _, err := h.store.GetItem(ctx, key, "story", "sto_a"); err != nil {
		t.Fatalf("the story row was not written: %v", err)
	}
	want := slices.Concat(mirror.ChangedTopics, mirror.ChangedTopics)
	if got := h.takeTopics(); !slices.Equal(got, want) {
		t.Errorf("topics = %v, want %v", got, want)
	}
	page := h.get("/r/" + slug + "/story/sto_a")
	if !strings.Contains(page, "gRPC fed story") || !strings.Contains(page, "plan.md") {
		t.Errorf("the item page does not show the story and its attachment:\n%s", page)
	}
	if _, err := h.items.PutItems(ctx, &satellepb.PutItemsRequest{Project: "rk-unseeded", Items: []*satellepb.Item{{Id: it.ID, Record: record}}}); code(err) != codes.FailedPrecondition {
		t.Fatalf("put items to an unseeded partition: %v", err)
	}
}

func TestNonLoopbackPeerIsRefused(t *testing.T) {
	h := start(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.RemoteAddr = "203.0.113.7:40000"
			next.ServeHTTP(w, r)
		})
	})
	h.seed()
	if _, err := h.chain.Heads(ctx, &chainpb.HeadsRequest{Project: key}); code(err) != codes.PermissionDenied {
		t.Fatalf("a non-loopback peer: %v, want PermissionDenied", err)
	}
}
