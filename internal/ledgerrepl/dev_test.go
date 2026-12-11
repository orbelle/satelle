package ledgerrepl

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/wire/chainpb"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type world struct {
	srv     *fakeserver.Server
	client  *hosted.Client
	project string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	srv := fakeserver.Start(t, "tok")
	c, err := hosted.Dial(srv.URL, hosted.NodeTokenStore{Server: srv.URL, Token: "tok"}, hosted.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	p, err := c.Projects.CreateProject(context.Background(), &satellepb.CreateProjectRequest{Slug: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	return &world{srv: srv, client: c, project: p.GetId()}
}

func (w *world) dev() *Dev { return &Dev{Client: w.client, Project: w.project, Server: w.srv.URL} }

func (w *world) serverHashes(item string) []string {
	var out []string
	for _, e := range w.srv.Events(w.project, item) {
		out = append(out, e.GetHash())
	}
	return out
}

type backend struct {
	name string
	open func() Store
}

func backends(t *testing.T) []backend {
	t.Helper()
	m := newMem()
	w := newWorld(t)
	return []backend{
		{"command", func() Store { return &ObjectStore{Objects: m, Name: "mem"} }},
		{"satelle.dev", func() Store { return w.dev() }},
	}
}

func forEach(t *testing.T, fn func(t *testing.T, open func() Store)) {
	for _, name := range []string{"command", "satelle.dev"} {
		t.Run(name, func(t *testing.T) {
			for _, b := range backends(t) {
				if b.name == name {
					fn(t, b.open)
				}
			}
		})
	}
}

func replOn(s *ledger.Store, st Store, out *bytes.Buffer) *Replicator {
	return &Replicator{Ledger: s, Store: st, Refs: kernel.BlobRefs, Out: out}
}

func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not return", what)
	}
}

func pushOn(t *testing.T, s *ledger.Store, st Store, items ...string) (Result, string) {
	t.Helper()
	var out bytes.Buffer
	var res Result
	var err error
	within(t, "push", func() { res, err = replOn(s, st, &out).Push(ctx, items...) })
	if err != nil {
		t.Fatalf("push: %v\n%s", err, out.String())
	}
	return res, out.String()
}

func pullOn(t *testing.T, s *ledger.Store, st Store, items ...string) (Result, string) {
	t.Helper()
	var out bytes.Buffer
	var res Result
	var err error
	within(t, "pull", func() { res, err = replOn(s, st, &out).Pull(ctx, items...) })
	if err != nil {
		t.Fatalf("pull: %v\n%s", err, out.String())
	}
	return res, out.String()
}

func held(t *testing.T, st Store, item string) []string {
	t.Helper()
	l, err := st.Chains(ctx, []string{item})
	if err != nil {
		t.Fatal(err)
	}
	events, err := st.Events(ctx, item, 0, l.Chains[item].Len)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		out = append(out, e.Hash)
	}
	return out
}

func hashesOf(events []ledger.Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.Hash)
	}
	return out
}

type offers struct {
	Store
	n int
}

func (o *offers) Offer(ctx context.Context, item string, seq int, events []ledger.Event) (int, string, error) {
	o.n++
	return o.Store.Offer(ctx, item, seq, events)
}

func TestPushOfAChainTheStoreExtendsWritesNothing(t *testing.T) {
	forEach(t, func(t *testing.T, open func() Store) {
		a, b := newStore(t), newStore(t)
		add(t, a, "it", "a", 5)
		if res, out := pushOn(t, a, open()); res.Events != 5 || res.Failed() {
			t.Fatalf("A's push %+v\n%s", res, out)
		}
		if _, err := b.Import(chain(t, a, "it")[:3]); err != nil {
			t.Fatal(err)
		}
		for _, items := range [][]string{nil, {"it"}} {
			st := &offers{Store: open()}
			res, out := pushOn(t, b, st, items...)
			if res.Events != 0 || res.Failed() || res.Items != 0 || st.n > 1 {
				t.Fatalf("B's push of %v: %+v after %d offer(s)\n%s", items, res, st.n, out)
			}
			if got, want := held(t, open(), "it"), hashesOf(chain(t, a, "it")); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("the store holds %v, want A's 5", got)
			}
		}
	})
}

func TestPushSameHashContinuesOnEveryStore(t *testing.T) {
	forEach(t, func(t *testing.T, open func() Store) {
		a, b := newStore(t), newStore(t)
		add(t, a, "it", "a", 3)
		pushOn(t, a, open())
		copyChain(t, a, b, "it")
		add(t, b, "it", "b", 2)
		res, out := pushOn(t, b, open())
		if res.Failed() || res.Events != 2 || res.Items != 1 {
			t.Fatalf("B's push %+v\n%s", res, out)
		}
		if got, want := held(t, open(), "it"), hashesOf(chain(t, b, "it")); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("store holds %v, want B's chain", got)
		}
		if res, out := pushOn(t, b, open()); res.Events != 0 || res.Failed() {
			t.Fatalf("rerun %+v\n%s", res, out)
		}
	})
}

func TestPushStopsAtADifferentHashOnEveryStore(t *testing.T) {
	forEach(t, func(t *testing.T, open func() Store) {
		a, b := newStore(t), newStore(t)
		add(t, a, "it", "s", 2)
		pushOn(t, a, open())
		copyChain(t, a, b, "it")
		add(t, a, "it", "a", 1)
		pushOn(t, a, open())
		add(t, b, "it", "b", 1)
		add(t, b, "other", "o", 2)
		res, out := pushOn(t, b, open())
		if len(res.Diverged) != 1 || res.Diverged[0].Item != "it" || res.Diverged[0].Seq != 2 || !res.Failed() {
			t.Fatalf("B's push %+v\n%s", res, out)
		}
		if !strings.Contains(out, "diverged: it at event 2: ") || !strings.Contains(out, "not pushed past it") {
			t.Errorf("output:\n%s", out)
		}
		if got := held(t, open(), "it"); len(got) != 3 || got[2] != chain(t, a, "it")[2].Hash {
			t.Errorf("the store's event 2 is not A's: %v", got)
		}
		if got := held(t, open(), "other"); len(got) != 2 {
			t.Errorf("the other item was not pushed: %v", got)
		}
	})
}

func TestPullRefusesAForkAtEveryLengthOnEveryStore(t *testing.T) {
	cases := []struct {
		name                 string
		shared, store, local int
		fork                 int
	}{
		{"longer store chain", 2, 3, 1, 2},
		{"equal tail", 2, 1, 1, 2},
		{"shorter, forked at its tail", 2, 1, 3, 2},
		{"shorter, forked before its tail", 1, 3, 5, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEach(t, func(t *testing.T, open func() Store) {
				a, b := newStore(t), newStore(t)
				add(t, a, "it", "s", c.shared)
				copyChain(t, a, b, "it")
				add(t, a, "it", "a", c.store)
				pushOn(t, a, open())
				add(t, b, "it", "b", c.local)
				before := chainFile(t, b, "it")
				for _, items := range [][]string{nil, {"it"}} {
					res, out := pullOn(t, b, open(), items...)
					if len(res.Diverged) != 1 || res.Diverged[0].Item != "it" || res.Diverged[0].Seq != c.fork || res.Events != 0 || !res.Failed() {
						t.Fatalf("pull %v: %+v, want a fork at %d\n%s", items, res, c.fork, out)
					}
					if want := "diverged: it at event " + strconv.Itoa(c.fork) + ": "; !strings.Contains(out, want) || !strings.Contains(out, "nothing appended") {
						t.Errorf("output lacks %q:\n%s", want, out)
					}
					if !bytes.Equal(before, chainFile(t, b, "it")) {
						t.Fatal("the local chain changed")
					}
				}
			})
		})
	}
}

func TestNamedItems(t *testing.T) {
	forEach(t, func(t *testing.T, open func() Store) {
		a := newStore(t)
		add(t, a, "it", "a", 2)
		add(t, a, "two", "a", 1)
		if _, err := replOn(a, open(), nil).Push(ctx, "nope"); err == nil || !strings.Contains(err.Error(), "no chain nope") {
			t.Fatalf("push of an unknown item: %v", err)
		}
		if res, out := pushOn(t, a, open(), "it"); res.Events != 2 || res.Items != 1 {
			t.Fatalf("push it: %+v\n%s", res, out)
		}
		if got := held(t, open(), "two"); len(got) != 0 {
			t.Fatalf("a push of it pushed two: %v", got)
		}
		res, out := pullOn(t, newStore(t), open(), "two")
		if len(res.Refused) != 1 || !strings.Contains(out, "the store holds no chain two") {
			t.Fatalf("pull of an item the store lacks: %+v\n%s", res, out)
		}
		b := newStore(t)
		if res, out := pullOn(t, b, open(), "it"); res.Events != 2 || res.Failed() {
			t.Fatalf("pull it: %+v\n%s", res, out)
		}
	})
}

func TestDevCarriesBlobs(t *testing.T) {
	w := newWorld(t)
	a := newStore(t)
	add(t, a, "it", "a", 1)
	_, sha := attach(t, a, "it", "plan", "# the plan\n")
	out, err := a.PutBlob([]byte("the performer's answer"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := a.Append("it", kernel.KindPerformerRun, "me", kernel.PerformerRun{State: "work", Output: out})
	if err != nil {
		t.Fatal(err)
	}
	if res, o := pushOn(t, a, w.dev()); res.Blobs != 2 || res.Events != 3 || len(res.Gaps) != 0 {
		t.Fatalf("push %+v\n%s", res, o)
	}
	names := map[string]string{}
	for _, at := range w.srv.Attachments() {
		names[at.GetName()] = at.GetSha256()
	}
	if names["plan"] != sha || names[PerformerOutputPrefix+run.ID] != out || len(names) != 2 {
		t.Fatalf("server attachments %v", names)
	}
	if res, o := pushOn(t, a, w.dev()); res.Blobs != 0 || res.Events != 0 {
		t.Fatalf("rerun %+v\n%s", res, o)
	}
	b := newStore(t)
	if res, o := pullOn(t, b, w.dev()); res.Blobs != 2 || res.Events != 3 || len(res.Gaps) != 0 {
		t.Fatalf("pull %+v\n%s", res, o)
	}
	for _, s := range []string{sha, out} {
		if _, err := b.GetBlob(s); err != nil {
			t.Errorf("blob %s: %v", s, err)
		}
	}
	gaps, err := b.BlobGaps("it", kernel.BlobRefs(chain(t, b, "it")))
	if err != nil || len(gaps) != 0 {
		t.Fatalf("gaps %v %v", gaps, err)
	}
}

func TestStatusOnEveryStore(t *testing.T) {
	forEach(t, func(t *testing.T, open func() Store) {
		a, b := newStore(t), newStore(t)
		add(t, a, "same", "s", 2)
		add(t, a, "ahead", "s", 2)
		add(t, a, "behind", "s", 2)
		add(t, a, "fork", "s", 2)
		add(t, a, "theirs", "s", 1)
		pushOn(t, a, open())
		for _, it := range []string{"same", "ahead", "behind", "fork"} {
			copyChain(t, a, b, it)
		}
		add(t, a, "behind", "a", 1)
		add(t, a, "fork", "a", 1)
		pushOn(t, a, open())
		add(t, b, "ahead", "b", 1)
		add(t, b, "fork", "b", 1)
		add(t, b, "mine", "b", 1)
		rows, err := replOn(b, open(), nil).Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, r := range rows {
			got[r.Item] = r.State
			wantFork := -1
			if r.Item == "fork" {
				wantFork = 2
			}
			if r.Fork != wantFork {
				t.Errorf("%s: Fork %d, want %d", r.Item, r.Fork, wantFork)
			}
			body, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]any
			if err := json.Unmarshal(body, &keys); err != nil {
				t.Fatal(err)
			}
			if len(keys) != 4 || keys["fork"] != nil || keys["Fork"] != nil {
				t.Errorf("%s: row serialises more than item, local, store and state: %s", r.Item, body)
			}
		}
		want := map[string]string{"same": InSync, "ahead": Ahead, "behind": Behind, "fork": "diverged at 2", "theirs": StoreOnly, "mine": LocalOnly}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %q, want %q (all %v)", k, got[k], v, got)
			}
		}
	})
}

func staleHeadErr(t *testing.T) error {
	t.Helper()
	st, err := status.New(codes.FailedPrecondition, "stale head").WithDetails(&chainpb.StaleHead{})
	if err != nil {
		t.Fatal(err)
	}
	return st.Err()
}

func refusedLine(t *testing.T, lines []string, prefix, has string) {
	t.Helper()
	if len(lines) != 1 || !strings.HasPrefix(lines[0], prefix) || !strings.Contains(lines[0], has) {
		t.Fatalf("refused %q, want one line starting %q containing %q", lines, prefix, has)
	}
}

func TestSyncAStoreRefusedItemStillSyncsTheRest(t *testing.T) {
	type env struct {
		w    *world
		a, b *ledger.Store
	}
	ahead := func(withBlob bool) func(t *testing.T, e env) {
		return func(t *testing.T, e env) {
			add(t, e.a, "bad", "x", 2)
			pushOn(t, e.a, e.w.dev())
			copyChain(t, e.a, e.b, "bad")
			if withBlob {
				attach(t, e.b, "bad", "plan", "# the plan\n")
				return
			}
			add(t, e.b, "bad", "y", 1)
		}
	}
	behind := func(withBlob bool) func(t *testing.T, e env) {
		return func(t *testing.T, e env) {
			add(t, e.a, "bad", "x", 2)
			copyChain(t, e.a, e.b, "bad")
			if withBlob {
				attach(t, e.a, "bad", "plan", "# the plan\n")
			} else {
				add(t, e.a, "bad", "x", 1)
			}
			pushOn(t, e.a, e.w.dev())
		}
	}
	cases := []struct {
		name      string
		setup     func(t *testing.T, e env)
		method    string
		err       func(t *testing.T) error
		untouched bool
		check     func(t *testing.T, e env, res SyncResult)
	}{
		{"offer refused", ahead(false), "Chain/Append", func(*testing.T) error { return status.Error(codes.InvalidArgument, "chain break") }, true,
			func(t *testing.T, e env, res SyncResult) {
				refusedLine(t, res.Push.Refused, "bad: Chain.Append refused by the store", "chain break")
			}},
		{"offer stale and short", ahead(false), "Chain/Append", staleHeadErr, true,
			func(t *testing.T, e env, res SyncResult) {
				refusedLine(t, res.Push.Refused, "bad:", "does not end at event 1")
			}},
		{"read refused at push", ahead(false), "Chain/Read", func(*testing.T) error { return status.Error(codes.DataLoss, "lost") }, true,
			func(t *testing.T, e env, res SyncResult) {
				refusedLine(t, res.Push.Refused, "bad: Chain.Read refused by the store", "lost")
			}},
		{"read refused at status", behind(false), "Chain/Read", func(*testing.T) error { return status.Error(codes.DataLoss, "lost") }, true,
			func(t *testing.T, e env, res SyncResult) {
				if len(res.Unsynced) != 1 || res.Unsynced[0].Item != "bad" || !strings.HasPrefix(res.Unsynced[0].State, "refused: bad:") {
					t.Fatalf("unsynced %+v", res.Unsynced)
				}
			}},
		{"attachment put refused", ahead(true), "PutAttachment", func(*testing.T) error { return status.Error(codes.InvalidArgument, "too odd") }, true,
			func(t *testing.T, e env, res SyncResult) {
				refusedLine(t, res.Push.Refused, "bad: AttachmentService.PutAttachment refused by the store", "too odd")
			}},
		{"attachment get refused", behind(true), "GetAttachment", func(*testing.T) error { return status.Error(codes.DataLoss, "lost") }, false,
			func(t *testing.T, e env, res SyncResult) {
				if len(res.Pull.Gaps) != 1 || res.Pull.Gaps[0].Item != "bad" || !strings.HasPrefix(res.Pull.Gaps[0].Why, "bad:") {
					t.Fatalf("gaps %+v", res.Pull.Gaps)
				}
				if got, want := hashesOf(chain(t, e.b, "bad")), e.w.serverHashes("bad"); strings.Join(got, ",") != strings.Join(want, ",") {
					t.Errorf("bad's events were not pulled: %v, want %v", got, want)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := env{w: newWorld(t), a: newStore(t), b: newStore(t)}
			add(t, e.a, "theirs", "t", 2)
			c.setup(t, e)
			pushOn(t, e.a, e.w.dev())
			add(t, e.b, "mine", "m", 2)
			localBefore := chainFile(t, e.b, "bad")
			storeBefore := e.w.serverHashes("bad")
			e.w.srv.RefuseItem(c.method, "bad", c.err(t))
			var out bytes.Buffer
			res, err := replOn(e.b, e.w.dev(), &out).Sync(ctx)
			if err != nil {
				t.Fatalf("sync: %v\n%s", err, out.String())
			}
			if got, want := e.w.serverHashes("mine"), hashesOf(chain(t, e.b, "mine")); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("mine was not pushed: %v\n%s", got, out.String())
			}
			if got, want := hashesOf(chain(t, e.b, "theirs")), hashesOf(chain(t, e.a, "theirs")); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("theirs was not pulled: %v\n%s", got, out.String())
			}
			if c.untouched {
				if !bytes.Equal(localBefore, chainFile(t, e.b, "bad")) {
					t.Error("B's bad changed")
				}
				if !res.Failed() {
					t.Error("a refused item did not fail the pass")
				}
			}
			if got := e.w.serverHashes("bad"); strings.Join(got, ",") != strings.Join(storeBefore, ",") {
				t.Errorf("the server's bad changed: %v", got)
			}
			c.check(t, e, res)
		})
	}
	t.Run("place refused", func(t *testing.T) {
		w := newWorld(t)
		a, b := newStore(t), newStore(t)
		add(t, a, "theirs", "t", 2)
		pushOn(t, a, w.dev())
		add(t, b, "mine", "m", 2)
		seed := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "seeded"})
		w.srv.RefuseItem("Chain/Append", seed, status.Error(codes.InvalidArgument, "no"))
		var out bytes.Buffer
		r := replOn(b, w.dev(), &out)
		r.Choose = &rules{}
		res, err := r.Sync(ctx)
		if err != nil {
			t.Fatalf("sync: %v\n%s", err, out.String())
		}
		refusedLine(t, res.Pull.Refused, seed+":", "no")
		if slices.Contains(res.Pull.Placed, seed) || len(chain(t, b, seed)) != 1 {
			t.Fatalf("placed %v, chain %d", res.Pull.Placed, len(chain(t, b, seed)))
		}
		if got := w.serverHashes("mine"); len(got) != 2 || len(chain(t, b, "theirs")) != 2 {
			t.Fatalf("mine on the server %v, theirs in B %d\n%s", got, len(chain(t, b, "theirs")), out.String())
		}
	})
	t.Run("store-wide failure still stops", func(t *testing.T) {
		w := newWorld(t)
		a, b := newStore(t), newStore(t)
		add(t, a, "theirs", "t", 2)
		pushOn(t, a, w.dev())
		add(t, b, "mine", "m", 2)
		w.srv.FailMethods("Append")
		if _, err := replOn(b, w.dev(), nil).Sync(ctx); err == nil || !strings.Contains(err.Error(), "Chain.Append") {
			t.Fatalf("sync: %v", err)
		}
	})
}

func TestSummaryCarriesRepo(t *testing.T) {
	for _, c := range []struct{ repo, want string }{{"web", "web"}, {"", ""}} {
		s, err := Summary(item.Item{ID: "x", Repo: c.repo}, "h", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s.GetRepo() != c.want {
			t.Errorf("Summary of repo %q sends %q, want %q", c.repo, s.GetRepo(), c.want)
		}
	}
}

const movedMsg = "item moved moved to project dest (prj_1) as sto_new"

var movedTarget = ledger.MovedTo{Project: "dest", ProjectID: "prj_1", Item: "sto_new"}

func TestPushMovedRefusalIsNotAFailure(t *testing.T) {
	for _, method := range []string{"Chain/Append", "AttachmentService/PutAttachment"} {
		t.Run(method, func(t *testing.T) {
			w := newWorld(t)
			s := newStore(t)
			add(t, s, "moved", "m", 2)
			attach(t, s, "moved", "doc.md", "# doc\n")
			add(t, s, "other", "o", 2)
			before := chainFile(t, s, "moved")
			w.srv.RefuseItem(method, "moved", status.Error(codes.FailedPrecondition, movedMsg))
			res, out := pushOn(t, s, w.dev())
			if res.Failed() || len(res.Refused) != 0 {
				t.Fatalf("a moved refusal failed the push: %+v\n%s", res, out)
			}
			if len(res.Moved) != 1 || res.Moved[0].Item != "moved" || res.Moved[0].To != movedTarget {
				t.Fatalf("moved %+v", res.Moved)
			}
			if !strings.Contains(out, "moved: moved moved to project dest (prj_1) as sto_new") {
				t.Errorf("push output does not report the move:\n%s", out)
			}
			if got, want := w.serverHashes("other"), hashesOf(chain(t, s, "other")); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("other was not pushed: %v", got)
			}
			if !bytes.Equal(before, chainFile(t, s, "moved")) {
				t.Error("the moved item's chain changed")
			}
			if to, ok, err := s.MovedRecord("moved"); err != nil || !ok || to != movedTarget {
				t.Errorf("moved record %+v, %v, %v", to, ok, err)
			}
		})
	}
}

func TestMovedItemSkippedByLaterPasses(t *testing.T) {
	t.Run("record", func(t *testing.T) {
		w := newWorld(t)
		s := newStore(t)
		add(t, s, "moved", "m", 2)
		add(t, s, "other", "o", 1)
		w.srv.RefuseItem("Chain/Append", "moved", status.Error(codes.FailedPrecondition, movedMsg))
		pushOn(t, s, w.dev())
		appends := func() int {
			n := 0
			for _, c := range w.srv.Calls() {
				if strings.Contains(c.Method, "Chain/Append") {
					n++
				}
			}
			return n
		}
		add(t, s, "moved", "late", 1)
		was := appends()
		res, out := pushOn(t, s, w.dev())
		if res.Failed() || len(res.Refused) != 0 || len(res.Moved) != 0 || strings.Contains(out, "moved") || strings.Contains(out, "refused") {
			t.Fatalf("a later push reported the moved item: %+v\n%s", res, out)
		}
		if appends() != was {
			t.Errorf("a later push offered the moved item: %d append call(s), want %d", appends(), was)
		}
		sres, err := replOn(s, w.dev(), nil).Sync(ctx)
		if err != nil || sres.Failed() || len(sres.Unsynced) != 0 {
			t.Fatalf("sync %+v, %v", sres, err)
		}
		sts, err := replOn(s, w.dev(), nil).Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range sts {
			if st.Item == "moved" && st.State != MovedPrefix+movedTarget.Text() {
				t.Errorf("status of moved = %q", st.State)
			}
		}
		res, out = pushOn(t, s, w.dev(), "moved")
		if res.Failed() || !strings.Contains(out, "moved: moved moved to project dest (prj_1) as sto_new; skipped") {
			t.Errorf("a named push of the moved item: %+v\n%s", res, out)
		}
	})
	t.Run("chain", func(t *testing.T) {
		w := newWorld(t)
		s := newStore(t)
		add(t, s, "moved", "m", 1)
		if _, err := s.Append("moved", item.KindUpdated, "satelle-server", map[string]any{"moved_to_project": "dest", "moved_to_item": "sto_new"}); err != nil {
			t.Fatal(err)
		}
		add(t, s, "moved", "late", 1)
		res, out := pushOn(t, s, w.dev())
		if res.Failed() || len(res.Moved) != 0 || len(w.serverHashes("moved")) != 0 {
			t.Fatalf("an item moved on its chain was pushed: %+v, %v\n%s", res, w.serverHashes("moved"), out)
		}
		sres, err := replOn(s, w.dev(), nil).Sync(ctx)
		if err != nil || sres.Failed() {
			t.Fatalf("sync %+v, %v", sres, err)
		}
	})
}

func TestOtherRefusalsStillFail(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
	}{
		{"other text", status.Error(codes.FailedPrecondition, "no")},
		{"another item", status.Error(codes.FailedPrecondition, "item someone moved to project dest (prj_1) as sto_new")},
		{"another code", status.Error(codes.InvalidArgument, movedMsg)},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			s := newStore(t)
			add(t, s, "moved", "m", 2)
			before := chainFile(t, s, "moved")
			w.srv.RefuseItem("Chain/Append", "moved", c.err)
			res, out := pushOn(t, s, w.dev())
			if !res.Failed() || len(res.Refused) != 1 || len(res.Moved) != 0 {
				t.Fatalf("refused %v moved %v\n%s", res.Refused, res.Moved, out)
			}
			if !bytes.Equal(before, chainFile(t, s, "moved")) {
				t.Error("the refused item's chain changed")
			}
			if _, ok, _ := s.MovedRecord("moved"); ok {
				t.Error("a refusal that is not a move was recorded as one")
			}
		})
	}
}

func TestPutSummariesSendsTheShapedItem(t *testing.T) {
	w := newWorld(t)
	h := w.home(t, nil)
	title, kind, status := "as recorded", "story", "backlog"
	if _, err := h.Ledger.Append("sto_shape", item.KindCreated, "me", item.Fields{Kind: &kind, Title: &title, Status: &status}); err != nil {
		t.Fatal(err)
	}
	if err := h.cache.Sync(h.Ledger); err != nil {
		t.Fatal(err)
	}
	d := w.dev()
	d.Ledger, d.Cache = h.Ledger, h.cache
	d.Shape = func(it *item.Item) { it.Title = "shaped: " + it.Title }
	if err := d.PutSummaries(ctx, []string{"sto_shape"}); err != nil {
		t.Fatal(err)
	}
	got := w.srv.Items(w.project)
	if len(got) != 1 {
		t.Fatalf("summaries = %d, want 1", len(got))
	}
	var rec item.Item
	if err := json.Unmarshal(got[0].GetRecord(), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Title != "shaped: as recorded" || got[0].GetTitle() != "shaped: as recorded" {
		t.Errorf("record title %q, summary title %q, want the shaped title", rec.Title, got[0].GetTitle())
	}
}

func TestBehindNamesItemsWhoseStoreHeadDiffers(t *testing.T) {
	w := newWorld(t)
	s := newStore(t)
	add(t, s, "same", "s", 2)
	add(t, s, "ahead", "a", 2)
	pushOn(t, s, w.dev())
	add(t, s, "ahead", "b", 1)
	add(t, s, "absent", "c", 1)
	got, err := replOn(s, w.dev(), nil).Behind(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"absent", "ahead"}; !slices.Equal(got, want) {
		t.Errorf("Behind = %v, want %v", got, want)
	}
}

func TestDevWatermark(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	d := w.dev()
	var _ Watermarker = d
	id := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "t"})
	got, err := d.Watermark(ctx)
	if err != nil || got != w.srv.Watermark(w.project) || got == 0 {
		t.Fatalf("Watermark = %d, %v; server %d", got, err, w.srv.Watermark(w.project))
	}
	w.srv.SeedEvent(w.project, id, "item.updated", "ada", map[string]string{"title": "u"})
	if moved, err := d.Watermark(ctx); err != nil || moved == got {
		t.Fatalf("Watermark after an event = %d, %v; was %d", moved, err, got)
	}
	w.srv.SetWatermarkUnimplemented(true)
	_, err = d.Watermark(ctx)
	if err == nil || !strings.Contains(err.Error(), "SyncService.Watermark") || !strings.Contains(err.Error(), codes.Unimplemented.String()) {
		t.Fatalf("Watermark on a server without it = %v", err)
	}
}
