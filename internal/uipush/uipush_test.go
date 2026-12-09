package uipush_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/uipush"
	"github.com/bobmcallan/satelle/internal/web"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestWireConstantsAreTheKernels(t *testing.T) {
	for got, want := range map[string]string{
		mirror.EventGateRun:         gate.KindRun,
		mirror.EventGateStart:       gate.KindStart,
		mirror.EventTransitioned:    item.KindTransitioned,
		mirror.EventAttachmentAdded: item.KindAttachmentAdd,
		mirror.EventUpdated:         item.KindUpdated,
		mirror.EventPerformerRun:    kernel.KindPerformerRun,
		mirror.GateReject:           gate.Reject,
		mirror.GateError:            gate.Error,
		mirror.TransitionSep:        gate.TransitionKey("", ""),
		mirror.UnknownModel:         kernel.UnknownModel,
	} {
		if got != want {
			t.Errorf("mirror has %q, the kernel %q", got, want)
		}
	}
}

type judge struct {
	mu      sync.Mutex
	answers []string
}

func (j *judge) Dispatch(_ context.Context, _ agent.Role, _ agent.Request) (agent.Result, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.answers) == 0 {
		return agent.Result{}, errors.New("no answer")
	}
	a := j.answers[0]
	j.answers = j.answers[1:]
	return agent.Result{Text: a, TokensIn: 40, TokensOut: 9}, nil
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func fixture(t *testing.T) (*kernel.Kernel, uipush.Source) {
	t.Helper()
	repo := t.TempDir()
	root := filepath.Join(repo, ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"flow\"\n[items]\nprefix = { story = \"sto\" }\n")
	write(t, filepath.Join(root, "agents.toml"), "[agents.judge]\ncommand = \"claude\"\nmodel = \"m\"\ntools = [\"Read\"]\n")
	write(t, filepath.Join(root, "skills", "look.md"), "Look at it.\n")
	write(t, filepath.Join(root, "workflows", "flow.toml"), `
[states.first]
start = true
[states.second]
[states.aside]
park = true
resumes = true
[states.last]
terminal = true
[gates.look]
skill = "look"
agent = "judge"
[[transition]]
from = ["first"]
to = "second"
groups = [{ gates = ["look"] }]
[[transition]]
from = ["second"]
to = "last"
[[transition]]
from = ["*"]
to = "aside"
`)
	k, err := kernel.Open(kernel.Options{Root: root, Runtime: filepath.Join(repo, "runtime"), Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = k.Close() })
	k.Git = nil
	k.Dispatcher = &judge{answers: []string{`{"verdict":"reject","notes":"not yet"}`, `{"verdict":"accept","notes":"fine"}`}}
	return k, uipush.Source{Ledger: k.Ledger, Cache: k.Cache, Workflows: k.Workflows, DataDir: root, RepoRoot: repo, RepoKey: "rk-test", Slug: "proj"}
}

func satelled(t *testing.T, instance string) (*httptest.Server, *mirror.Store) {
	t.Helper()
	t.Setenv("SATELLE_HOME", t.TempDir())
	s, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var first atomic.Bool
	var held atomic.Int64
	next := web.NewMirrorWithInstance(s, instance).Handler
	t.Cleanup(func() {
		if t.Failed() {
			return
		}
		if d := time.Duration(held.Load()); d <= uipush.Timeout {
			t.Errorf("the satelled's first /ingest/snapshot was held %v, not longer than uipush.Timeout %v", d, uipush.Timeout)
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/ingest/snapshot" && first.CompareAndSwap(false, true) {
			start := time.Now()
			select {
			case <-time.After(snapshotHold):
			case <-r.Context().Done():
			}
			held.Store(int64(time.Since(start)))
		}
		next.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, s
}

const snapshotHold = uipush.Timeout + 500*time.Millisecond

var noDeadline = &http.Client{}

func get(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", url, resp.StatusCode, b)
	}
	return string(b)
}

func TestPushRoundTrip(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	srv, store := satelled(t, "inst")
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}

	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Pushed"), Body: ptr("what to do"), Criteria: ptr([]string{"it lands"}), Assignees: ptr([]string{"ann"})}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Attach(it.ID, "notes.md", []byte("# Notes\n\nsome **text**"), "text/markdown", "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Attach(it.ID, "blob.bin", []byte{0, 1, 2}, "", "ann"); err != nil {
		t.Fatal(err)
	}
	if res, err := k.Transition(ctx, it.ID, "second", "ann"); err != nil || res.Moved {
		t.Fatalf("first presentation: moved=%v err=%v", res.Moved, err)
	}
	if res, err := k.Transition(ctx, it.ID, "second", "ann"); err != nil || !res.Moved {
		t.Fatalf("second presentation: moved=%v err=%v", res.Moved, err)
	}
	if _, err := k.Seat(it.ID, "sess", "local:/x", "", "ann"); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if seeded, _ := store.PartitionSeeded(ctx, "rk-test"); !seeded {
		t.Fatal("the fallback full snapshot did not seed the partition")
	}

	page := get(t, srv.URL+"/r/proj/story/"+it.ID)
	for _, want := range []string{
		"Pushed", "what to do", "<li>it lands</li>", "ann",
		"park · resumes", "outcome-refused", "not yet", "outcome-moved", "40 in · 9 out",
		"<h1>Notes</h1>", "text/markdown", "application/octet-stream", "body not pushed",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("story page missing %q", want)
		}
	}
	if i := strings.Index(page, `aria-current="step"`); i < 0 || !strings.HasPrefix(strings.TrimSpace(page[i+len(`aria-current="step">`):]), `<span class="wf-node">second</span>`) {
		t.Error("the route does not mark the item's current state")
	}
	if home := get(t, srv.URL+"/r/proj/"); !strings.Contains(home, "sess · local:/x · unverified") {
		t.Error("the seat was not pushed")
	}
	if wf := get(t, srv.URL+"/r/proj/doc/workflows/flow"); !strings.Contains(wf, ".satelle/workflows/flow.toml") {
		t.Error("the workflow doc lacks its source")
	}
	if settings := get(t, srv.URL+"/r/proj/settings"); !strings.Contains(settings, "workflows.default") {
		t.Error("settings rows were not pushed")
	}

	other, err := k.Create(item.Fields{Kind: ptr("task"), Title: ptr("Second item")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Update(it.ID, item.Fields{Title: ptr("Renamed")}, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := k.Release(it.ID, "sess", "ann"); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{other.ID, it.ID}); err != nil {
		t.Fatal(err)
	}
	if list := get(t, srv.URL+"/r/proj/fragment/stories"); !strings.Contains(list, "Renamed") {
		t.Error("the edit did not merge")
	}
	if list := get(t, srv.URL+"/r/proj/fragment/tasks"); !strings.Contains(list, "Second item") {
		t.Error("the new item did not merge")
	}
	if home := get(t, srv.URL+"/r/proj/"); strings.Contains(home, "engaged") {
		t.Error("the released seat is still shown")
	}
}

func TestSeedInstanceAndRemove(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	if _, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Seeded")}, "ann"); err != nil {
		t.Fatal(err)
	}
	srv, store := satelled(t, "inst")
	if err := (uipush.Client{Endpoint: srv.URL, InstanceID: "elsewhere", HTTP: noDeadline}).Seed(ctx, src); !errors.Is(err, uipush.ErrOtherInstance) {
		t.Fatalf("seed into another home's satelled: %v", err)
	}
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}
	if err := c.Seed(ctx, src); err != nil {
		t.Fatal(err)
	}
	if list := get(t, srv.URL+"/r/proj/fragment/stories"); !strings.Contains(list, "Seeded") {
		t.Error("seed did not land")
	}
	if err := c.Remove(ctx, "rk-test"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.GetPartition(ctx, "rk-test"); ok {
		t.Error("partition survived remove")
	}
	if err := (uipush.Client{Endpoint: "http://127.0.0.1:1"}).Push(ctx, src, nil); err == nil {
		t.Error("a push to nothing listening reported success")
	}
}

func TestPushCarriesTheSignedInUser(t *testing.T) {
	ctx := context.Background()
	_, src := fixture(t)
	srv, store := satelled(t, "inst")
	src.User = &mirror.User{Name: "Ada", Email: "ada@example.com"}
	if err := (uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}).Push(ctx, src, nil); err != nil {
		t.Fatal(err)
	}
	if u := store.SignedIn(ctx); u == nil || *u != *src.User {
		t.Fatalf("satelled's signed-in user = %+v, want %+v", u, src.User)
	}
	if page := get(t, srv.URL+"/"); !strings.Contains(page, `aria-label="Signed in as Ada (ada@example.com)">A</span>`) {
		t.Errorf("the landing page's top bar does not show Ada")
	}
}

func TestDeltaPushCarriesTheSignedInUser(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	srv, store := satelled(t, "inst")
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}
	if err := c.Push(ctx, src, nil); err != nil {
		t.Fatal(err)
	}
	if seeded, _ := store.PartitionSeeded(ctx, "rk-test"); !seeded || store.SignedIn(ctx) != nil {
		t.Fatalf("seeded %v, signed in %+v", seeded, store.SignedIn(ctx))
	}
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("After sign-in")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	src.User = &mirror.User{Name: "Ada", Email: "ada@example.com"}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if u := store.SignedIn(ctx); u == nil || *u != *src.User {
		t.Fatalf("after the delta, signed in = %+v", u)
	}
	if page := get(t, srv.URL+"/"); !strings.Contains(page, `aria-label="Signed in as Ada (ada@example.com)">A</span>`) {
		t.Error("the top bar does not show Ada after a delta push")
	}
	if rows := get(t, srv.URL+"/r/proj/fragment/stories"); !strings.Contains(rows, "After sign-in") {
		t.Error("the delta's change did not merge")
	}
	src.User = nil
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if u := store.SignedIn(ctx); u != nil {
		t.Fatalf("after a signed-out delta, signed in = %+v", u)
	}
}

func TestDeltaListsIdentityAndWorkflows(t *testing.T) {
	_, src := fixture(t)
	src.User = &mirror.User{Name: "Ada", Email: "ada@example.com"}
	snap, err := uipush.Delta(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(snap.Kinds, "identity") || !slices.Contains(snap.Kinds, "doc") {
		t.Fatalf("delta kinds = %v", snap.Kinds)
	}
	if len(snap.Docs) != len(src.Workflows) {
		t.Fatalf("delta carries %d workflow docs, the repo has %d", len(snap.Docs), len(src.Workflows))
	}
	for name := range src.Workflows {
		if !slices.ContainsFunc(snap.Docs, func(d json.RawMessage) bool {
			var doc mirror.Doc
			return json.Unmarshal(d, &doc) == nil && doc.Kind == mirror.DocKindWorkflows && doc.Name == name
		}) {
			t.Errorf("delta lacks workflow %q", name)
		}
	}
	var meta mirror.IdentityMeta
	if err := json.Unmarshal(snap.Identity, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.ProjectName != "proj" || meta.RepoRoot != src.RepoRoot || meta.User == nil || *meta.User != *src.User {
		t.Fatalf("delta identity = %+v", meta)
	}
}

func TestDeltaCarriesBoard(t *testing.T) {
	k, src := fixture(t)
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("on the board")}, "me")
	if err != nil {
		t.Fatal(err)
	}
	src.Hosted = &mirror.HostedMeta{Server: "https://satelle.dev", Project: "prj_1"}
	var placed []string
	src.Board = func(stories []item.Item) mirror.Board {
		col := mirror.BoardColumn{Name: "all", Stories: []string{}}
		for _, s := range stories {
			placed = append(placed, s.ID)
			col.Stories = append(col.Stories, s.ID)
		}
		return mirror.Board{Columns: []mirror.BoardColumn{col}}
	}
	snap, err := uipush.Delta(src, []string{it.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(snap.Kinds, mirror.KindBoard) || !slices.Contains(snap.Kinds, "identity") {
		t.Fatalf("delta kinds = %v, want board and identity", snap.Kinds)
	}
	var board mirror.Board
	if err := json.Unmarshal(snap.Board, &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Columns) != 1 || !slices.Equal(board.Columns[0].Stories, []string{it.ID}) || !slices.Equal(placed, []string{it.ID}) {
		t.Fatalf("delta board = %+v (placed %v)", board, placed)
	}
	var meta mirror.IdentityMeta
	if err := json.Unmarshal(snap.Identity, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Hosted == nil || *meta.Hosted != *src.Hosted {
		t.Fatalf("delta identity.hosted = %+v", meta.Hosted)
	}
	full, err := uipush.Full(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Board) == 0 {
		t.Fatal("full snapshot carries no board")
	}
}

func storyRow(body, id string) string {
	at := strings.Index(body, `data-expand-url="fragment/story/`+id+`"`)
	if at < 0 {
		return ""
	}
	start := strings.LastIndex(body[:at], "<tr")
	end := strings.Index(body[at:], "</tr>")
	if start < 0 || end < 0 {
		return ""
	}
	return body[start : at+end]
}

func reloadWorkflows(t *testing.T, k *kernel.Kernel, src *uipush.Source) {
	t.Helper()
	wfs, err := workflow.Load(filepath.Join(src.DataDir, kernel.WorkflowsDir))
	if err != nil {
		t.Fatal(err)
	}
	src.Workflows = wfs
	k.Workflows = wfs
}

func TestDeltaPushCarriesAnAddedOrChangedWorkflow(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	srv, store := satelled(t, "inst")
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}
	if err := c.Seed(ctx, src); err != nil {
		t.Fatal(err)
	}
	if seeded, _ := store.PartitionSeeded(ctx, "rk-test"); !seeded {
		t.Fatal("the seed did not seed the partition")
	}

	write(t, filepath.Join(src.DataDir, "workflows", "breakglass.toml"), `
[states.open]
start = true
[states.closed]
terminal = true
[[transition]]
from = ["open"]
to = "closed"
`)
	reloadWorkflows(t, k, &src)
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Breakglass done"), Workflow: ptr("breakglass")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if res, err := k.Transition(ctx, it.ID, "closed", "ann"); err != nil || !res.Moved {
		t.Fatalf("close: moved=%v err=%v", res.Moved, err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	row := storyRow(get(t, srv.URL+"/r/proj/fragment/stories"), it.ID)
	if row == "" {
		t.Fatal("the delta's item has no row in the stories fragment")
	}
	for _, want := range []string{`data-status="closed"`, `data-workflow="breakglass"`, `data-terminal="1"`, `st-terminal`} {
		if !strings.Contains(row, want) {
			t.Errorf("the added workflow's terminal row lacks %s: %s", want, row)
		}
	}

	if wf := get(t, srv.URL+"/r/proj/fragment/workflow/flow"); strings.Contains(wf, ">approved<") {
		t.Fatal("the seeded flow already has an approved state")
	}
	flow := filepath.Join(src.DataDir, "workflows", "flow.toml")
	b, err := os.ReadFile(flow)
	if err != nil {
		t.Fatal(err)
	}
	write(t, flow, string(b)+"[states.approved]\n")
	reloadWorkflows(t, k, &src)
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if wf := get(t, srv.URL+"/r/proj/fragment/workflow/flow"); !strings.Contains(wf, ">approved<") {
		t.Error("the changed workflow's new state did not reach satelled")
	}
}

func TestSeedPushesTheNewestVersionOfEachAttachment(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	srv, store := satelled(t, "inst")
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Re-planned")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []struct{ name, body string }{{"plan.md", "# Plan\n\nfirst draft"}, {"plan.md", "# Plan\n\nsecond draft"}, {"notes.md", "# Notes\n\nonce"}} {
		if _, err := k.Attach(it.ID, a.name, []byte(a.body), "text/markdown", "ann"); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Seed(ctx, src); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if n, _ := store.CountItems(ctx, "rk-test", "story_doc"); n != 2 {
		t.Fatalf("story_doc rows = %d, want 2", n)
	}
	page := get(t, srv.URL+"/r/proj/story/"+it.ID)
	if !strings.Contains(page, "second draft") || !strings.Contains(page, "2 versions") || strings.Contains(page, "first draft") {
		t.Errorf("the page does not show the newest plan with its count")
	}
	if strings.Count(page, " versions") != 1 {
		t.Errorf("a single-version attachment shows a count")
	}
	if _, err := k.Attach(it.ID, "plan.md", []byte("# Plan\n\nthird draft"), "text/markdown", "ann"); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	page = get(t, srv.URL+"/r/proj/story/"+it.ID)
	if !strings.Contains(page, "third draft") || !strings.Contains(page, "3 versions") {
		t.Errorf("after the delta the page does not show the third version")
	}
	if n, _ := store.CountItems(ctx, "rk-test", "story_doc"); n != 2 {
		t.Errorf("after the delta, story_doc rows = %d, want 2", n)
	}
}

func TestReportSeesRefusedSnapshot(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Reported")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		full bool
		err  error
	}
	var got []outcome
	record := func(full bool, err error) { got = append(got, outcome{full, err}) }

	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.Header().Set("X-Satelle-Instance", "inst")
			return
		}
		http.Error(w, `mirror: snapshot has duplicate item kind=ledger_event id="deadbeef"`, http.StatusInternalServerError)
	}))
	t.Cleanup(refusing.Close)
	c := uipush.Client{Endpoint: refusing.URL, InstanceID: "inst", Report: record}
	if err := c.Seed(ctx, src); err == nil {
		t.Fatal("a refused seed reported success")
	}
	if len(got) != 1 || !got[0].full || got[0].err == nil || !strings.Contains(got[0].err.Error(), `kind=ledger_event id="deadbeef"`) {
		t.Fatalf("seed outcome %+v", got)
	}

	got = nil
	srv, _ := satelled(t, "inst")
	c = uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline, Report: record}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].full || got[0].err != nil {
		t.Fatalf("a delta to an unseeded partition: outcomes %+v, want one full success", got)
	}

	got = nil
	c = uipush.Client{Endpoint: "http://127.0.0.1:1", Report: record}
	if err := c.Seed(ctx, src); err == nil {
		t.Fatal("a seed to nothing listening reported success")
	}
	if err := c.Push(ctx, src, []string{it.ID}); err == nil {
		t.Fatal("a push to nothing listening reported success")
	}
	if len(got) != 0 {
		t.Fatalf("an unreachable satelled reported %+v", got)
	}
}

func TestPushedSeatsCarryTheMachine(t *testing.T) {
	k, src := fixture(t)
	a, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("a")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	k.Machine, k.Host = "m1", "h1"
	if _, err := k.Seat(a.ID, "s-here", "local:/x", "", "ann"); err != nil {
		t.Fatal(err)
	}
	k.Machine, k.Host = "", ""
	if _, err := k.Seat(a.ID, "s-old", "local:/x", "", "ann"); err != nil {
		t.Fatal(err)
	}
	snap, err := uipush.Full(src)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range snap.Seats {
		var s mirror.Seat
		if err := json.Unmarshal(r, &s); err != nil {
			t.Fatal(err)
		}
		got[s.Session] = s.Machine + "/" + s.Host
	}
	if got["s-here"] != "m1/h1" || got["s-old"] != "/" || len(got) != 2 {
		t.Fatalf("seat rows %v, want s-here m1/h1 and s-old with none", got)
	}
}

func TestConfirm(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Confirmed")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		full bool
		err  error
	}
	var got []outcome
	record := func(full bool, err error) { got = append(got, outcome{full, err}) }
	srv, store := satelled(t, "inst")
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline, Report: record}

	if err := c.Confirm(ctx, src); err != nil {
		t.Fatal(err)
	}
	first, ok, err := store.GetPartition(ctx, "rk-test")
	if err != nil || !ok {
		t.Fatalf("Confirm on an empty mirror did not create the partition: ok=%v err=%v", ok, err)
	}
	row, err := store.GetItem(ctx, "rk-test", "story", it.ID)
	if err != nil || !strings.Contains(row, "Confirmed") {
		t.Fatalf("Confirm on an empty mirror did not post the story row: %q %v", row, err)
	}

	if err := c.Confirm(ctx, src); err != nil {
		t.Fatal(err)
	}
	second, _, _ := store.GetPartition(ctx, "rk-test")
	if second.Seq != first.Seq {
		t.Errorf("an unchanged Confirm applied a snapshot: seq %d → %d", first.Seq, second.Seq)
	}
	if second.UpdatedAt == first.UpdatedAt {
		t.Error("an unchanged Confirm did not move updated_at")
	}
	if again, _ := store.GetItem(ctx, "rk-test", "story", it.ID); again != row {
		t.Error("an unchanged Confirm touched the story row")
	}

	if _, err := k.Update(it.ID, item.Fields{Title: ptr("Changed")}, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	afterDelta, _, _ := store.GetPartition(ctx, "rk-test")
	if err := c.Confirm(ctx, src); err != nil {
		t.Fatal(err)
	}
	third, _, _ := store.GetPartition(ctx, "rk-test")
	if third.Seq != afterDelta.Seq {
		t.Errorf("Confirm after a delta applied a full body: seq %d → %d; the delta must keep the digest matching", afterDelta.Seq, third.Seq)
	}
	if row, _ := store.GetItem(ctx, "rk-test", "story", it.ID); !strings.Contains(row, "Changed") {
		t.Errorf("the delta did not carry the edit: %q", row)
	}
	var confirms []outcome
	for _, o := range got {
		if o.full {
			confirms = append(confirms, o)
		}
	}
	if len(confirms) != 3 {
		t.Fatalf("Report saw %+v, want three full outcomes from Confirm", got)
	}
	for _, o := range confirms {
		if o.err != nil {
			t.Errorf("Confirm reported %v", o.err)
		}
	}

	got = nil
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if err := (uipush.Client{Endpoint: closed.URL, InstanceID: "inst", Report: record}).Confirm(ctx, src); err == nil {
		t.Fatal("a Confirm to nothing listening reported success")
	}
	if len(got) != 0 {
		t.Fatalf("an unreachable satelled reported %+v", got)
	}
}

func TestSettingsCarryTagColours(t *testing.T) {
	if uipush.UIFile != kernel.UIFile {
		t.Fatalf("uipush pushes %q, the kernel loads %q", uipush.UIFile, kernel.UIFile)
	}
	_, src := fixture(t)
	rows := func() map[string]mirror.SettingRow {
		t.Helper()
		snap, err := uipush.Full(src)
		if err != nil {
			t.Fatal(err)
		}
		var blob mirror.Settings
		if err := json.Unmarshal(snap.Settings, &blob); err != nil {
			t.Fatal(err)
		}
		out := map[string]mirror.SettingRow{}
		for _, r := range blob.Rows {
			if strings.HasPrefix(r.FieldID, "ui.") {
				out[r.FieldID] = r
			}
		}
		return out
	}
	if got := rows(); len(got) != 0 {
		t.Fatalf("no %s pushed rows %v", kernel.UIFile, got)
	}
	write(t, filepath.Join(src.DataDir, kernel.UIFile), "[tag_colours]\n\"priority:high\" = \"ok\"\nsurface = \"warn\"\n")
	got := rows()
	for id, want := range map[string]string{"ui.tag_colours.priority:high": "ok", "ui.tag_colours.surface": "warn"} {
		r, ok := got[id]
		if !ok || r.Value != want || r.Section != "ui" {
			t.Errorf("row %s: %+v (present %v), want value %q in section ui", id, r, ok, want)
		}
	}
	if len(got) != 2 {
		t.Errorf("pushed %d ui rows, want 2: %v", len(got), got)
	}
}

type fetchingJudge struct {
	mu      sync.Mutex
	answers []string
	fetch   func() string
	seen    []string
}

func (j *fetchingJudge) Dispatch(_ context.Context, _ agent.Role, _ agent.Request) (agent.Result, error) {
	row := j.fetch()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.seen = append(j.seen, row)
	a := j.answers[0]
	j.answers = j.answers[1:]
	return agent.Result{Text: a}, nil
}

func TestSatelledShowsAGateRunning(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	srv, _ := satelled(t, "inst")
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}
	k.Progress = func(id string) {
		if err := c.Push(ctx, src, []string{id}); err != nil {
			t.Error(err)
		}
	}
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Watched")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	stories := func() string { return get(t, srv.URL+"/r/proj/fragment/stories") }
	j := &fetchingJudge{answers: []string{`{"verdict":"reject","notes":"not yet"}`, `{"verdict":"accept","notes":"fine"}`}, fetch: stories}
	k.Dispatcher = j
	live := func(row string) bool {
		return strings.Contains(row, `<b class="gates tone-live">1</b> <b class="run live">1</b>`)
	}

	if res, err := k.Transition(ctx, it.ID, "second", "ann"); err != nil || res.Moved {
		t.Fatalf("first presentation: moved=%v err=%v", res.Moved, err)
	}
	if !live(j.seen[0]) {
		t.Errorf("satelled did not show the gate running while it ran:\n%s", j.seen[0])
	}
	if row := stories(); strings.Contains(row, "stage-chip") || !strings.Contains(row, `<td class="col-reviews">—</td>`) {
		t.Errorf("after the rejecting first round the story has not moved, so its progress is blank again, with no push by the test:\n%s", row)
	}

	if _, err := k.Ledger.Append(it.ID, gate.KindStart, "ann", gate.Start{Transition: gate.TransitionKey("first", "second"), Gate: "look", Attempt: "att_orphan", Seq: 1}); err != nil {
		t.Fatal(err)
	}
	if err := k.Cache.SyncItem(k.Ledger, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if row := stories(); !live(row) {
		t.Errorf("a start with no gate launched is not shown running (the accepted limit):\n%s", row)
	}

	if res, err := k.Transition(ctx, it.ID, "second", "ann"); err != nil || !res.Moved {
		t.Fatalf("second presentation: moved=%v err=%v", res.Moved, err)
	}
	if !live(j.seen[1]) {
		t.Errorf("the second round was not shown running:\n%s", j.seen[1])
	}
	if row := stories(); strings.Contains(row, "run live") || strings.Contains(row, "tone-live") || !strings.Contains(row, "tone-ok") {
		t.Errorf("after the move, with no push by the test:\n%s", row)
	}
}

func TestPushShowsGateModelsOnItemPage(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	srv, _ := satelled(t, "inst")
	c := uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: noDeadline}

	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Models pushed")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	runs := []gate.Result{
		{
			Transition: gate.TransitionKey("first", "second"),
			Gate:       "single-with-model",
			Binding:    "r1",
			Model:      "claude-sonnet-4-6",
			Result:     gate.Accept,
			TokensIn:   50,
			TokensOut:  12,
			DurationMS: 1400,
			Attempt:    "att_1",
		},
		{
			Transition: gate.TransitionKey("first", "second"),
			Gate:       "single-no-model",
			Binding:    "r2",
			Result:     gate.Reject,
			Notes:      "needs detail",
			Attempt:    "att_1",
		},
		{
			Transition: gate.TransitionKey("first", "second"),
			Gate:       "panel-mixed",
			Binding:    "r1,r2",
			Result:     gate.Reject,
			TokensIn:   160,
			TokensOut:  30,
			DurationMS: 2800,
			Attempt:    "att_1",
			Members: []gate.Member{
				{Binding: "r1", Model: "gpt-5.4", Result: gate.Accept, TokensIn: 100, TokensOut: 20, DurationMS: 1800},
				{Binding: "r2", Result: gate.Reject, TokensIn: 60, TokensOut: 10, DurationMS: 1000},
			},
		},
	}
	for _, r := range runs {
		if _, err := k.Ledger.Append(it.ID, gate.KindRun, "ann", r); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.Cache.SyncItem(k.Ledger, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}

	page := get(t, srv.URL+"/r/proj/story/"+it.ID)
	vStart := strings.Index(page, "<h4>Verdicts</h4>")
	vEnd := strings.Index(page, "<h4>Attachments</h4>")
	if vStart < 0 || vEnd < vStart {
		t.Fatalf("pushed story page missing Verdicts section:\n%s", page)
	}
	verdicts := page[vStart:vEnd]
	ordered := []string{
		"<th>Gate</th><th>Binding</th><th>Model</th><th>Result</th>",
		"<td>single-with-model</td>",
		`<td class="meta">r1</td>`,
		`<td class="meta verdict-model">claude-sonnet-4-6</td>`,
		`<td><span class="verdict-result">accept</span></td>`,
		"<td>single-no-model</td>",
		`<td class="meta">r2</td>`,
		`<td class="meta verdict-model">unknown</td>`,
		`<td><span class="verdict-result">reject</span></td>`,
		"<td>panel-mixed</td>",
		`<td class="meta">r1,r2</td>`,
		`<td class="meta verdict-model">—</td>`,
		`<td><span class="verdict-result">reject</span></td>`,
		`<tr class="verdict verdict-member v-accept">`,
		`<td class="meta">r1</td>`,
		`<td class="meta verdict-model">gpt-5.4</td>`,
		`<td><span class="verdict-result">accept</span></td>`,
		"100 in · 20 out",
		"1.8s",
		`<tr class="verdict verdict-member v-reject">`,
		`<td class="meta">r2</td>`,
		`<td class="meta verdict-model">unknown</td>`,
		`<td><span class="verdict-result">reject</span></td>`,
		"60 in · 10 out",
		"1.0s",
	}
	at := 0
	for _, want := range ordered {
		i := strings.Index(verdicts[at:], want)
		if i < 0 {
			t.Errorf("pushed story Verdicts missing %q after offset %d:\n%s", want, at, verdicts)
			break
		}
		at += i + len(want)
	}
}

func countingSatelled(t *testing.T, refuse func(body []byte) bool) (uipush.Client, *mirror.Store, *atomic.Int32) {
	t.Helper()
	t.Setenv("SATELLE_HOME", t.TempDir())
	store, err := mirror.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	snapshots := &atomic.Int32{}
	inner := web.NewMirrorWithInstance(store, "inst").Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/ingest/snapshot" {
			snapshots.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if refuse != nil && refuse(body) {
				http.Error(w, "refused", http.StatusInternalServerError)
				return
			}
			r.Body = io.NopCloser(strings.NewReader(string(body)))
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return uipush.Client{Endpoint: srv.URL, InstanceID: "inst", HTTP: &http.Client{Timeout: 30 * time.Second}}, store, snapshots
}

func TestConfirmPostsNoSnapshotWhenHashMatches(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	if _, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Steady")}, "ann"); err != nil {
		t.Fatal(err)
	}
	c, store, snapshots := countingSatelled(t, nil)

	if err := c.Confirm(ctx, src); err != nil {
		t.Fatal(err)
	}
	if n := snapshots.Load(); n != 1 {
		t.Fatalf("seeding Confirm posted %d snapshots, want 1", n)
	}
	if hash, err := store.SnapshotHash(ctx, "rk-test"); err != nil || hash == "" {
		t.Fatalf("the applied snapshot recorded no hash: %q %v", hash, err)
	}
	seeded, _, _ := store.GetPartition(ctx, "rk-test")

	for i := range 10 {
		if err := c.Confirm(ctx, src); err != nil {
			t.Fatalf("idle confirm %d: %v", i, err)
		}
	}
	if n := snapshots.Load(); n != 1 {
		t.Errorf("idle confirms with a matching hash posted %d snapshots", n-1)
	}
	if p, _, _ := store.GetPartition(ctx, "rk-test"); p.Seq != seeded.Seq {
		t.Errorf("idle confirms applied a snapshot: seq %d -> %d", seeded.Seq, p.Seq)
	}
}

func TestConfirmAfterDeltaPostsNoSnapshot(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Busy")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	c, store, snapshots := countingSatelled(t, nil)
	if err := c.Confirm(ctx, src); err != nil {
		t.Fatal(err)
	}
	if n := snapshots.Load(); n != 1 {
		t.Fatalf("seeding Confirm posted %d snapshots, want 1", n)
	}

	if _, err := k.Update(it.ID, item.Fields{Title: ptr("Busy, edited")}, "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Attach(it.ID, "notes.md", []byte("# Notes"), "text/markdown", "ann"); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if n := snapshots.Load(); n != 2 {
		t.Fatalf("the delta push posted %d snapshots in all, want 2", n)
	}
	afterDelta, _, _ := store.GetPartition(ctx, "rk-test")

	for i := range 5 {
		if err := c.Confirm(ctx, src); err != nil {
			t.Fatalf("confirm %d after the delta: %v", i, err)
		}
	}
	if n := snapshots.Load(); n != 2 {
		t.Errorf("confirms after a delta posted %d snapshots, want none", n-2)
	}
	if p, _, _ := store.GetPartition(ctx, "rk-test"); p.Seq != afterDelta.Seq {
		t.Errorf("confirms after a delta applied a snapshot: seq %d -> %d", afterDelta.Seq, p.Seq)
	}
}

func TestConfirmAfterFailedDeltaPostsSnapshot(t *testing.T) {
	ctx := context.Background()
	k, src := fixture(t)
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("Fragile")}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	var refused atomic.Bool
	c, store, snapshots := countingSatelled(t, func(body []byte) bool {
		return strings.Contains(string(body), `"merge_kinds"`) && refused.CompareAndSwap(false, true)
	})
	if err := c.Confirm(ctx, src); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Update(it.ID, item.Fields{Title: ptr("Fragile, edited")}, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := c.Push(ctx, src, []string{it.ID}); err == nil {
		t.Fatal("the refused delta push reported success")
	}
	before := snapshots.Load()
	if err := c.Confirm(ctx, src); err != nil {
		t.Fatal(err)
	}
	if n := snapshots.Load() - before; n != 1 {
		t.Fatalf("Confirm after a failed delta posted %d snapshots, want 1 full body", n)
	}
	full, err := uipush.Full(src)
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := store.SnapshotHash(ctx, "rk-test"); h != mirror.StateDigest(full) {
		t.Errorf("snap_hash %q after the full post, want %q", h, mirror.StateDigest(full))
	}
	if row, _ := store.GetItem(ctx, "rk-test", "story", it.ID); !strings.Contains(row, "Fragile, edited") {
		t.Errorf("the full post did not carry the edit: %q", row)
	}
}

func TestStateDigestSurvivesWire(t *testing.T) {
	k, src := fixture(t)
	if _, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr(`<&> "quoted" — café 日本`)}, "ann"); err != nil {
		t.Fatal(err)
	}
	snap, err := uipush.Full(src)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var back mirror.Snapshot
	if err := json.Unmarshal(body, &back); err != nil {
		t.Fatal(err)
	}
	if mirror.StateDigest(snap) != mirror.StateDigest(back) {
		t.Fatal("the state digest changed across the wire; client and satelled would never match")
	}
}
