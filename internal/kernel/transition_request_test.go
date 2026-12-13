//go:build !windows

package kernel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
)

const trFlow = `
[states.a]
start = true
hold = { rounds = 1, to = "blocked" }
[states.b]
[states.blocked]
park = true
resumes = true
[states.done]
terminal = true

[gates.review]
skill = "review"
agent = "r1"

[[transition]]
from = ["a"]
to = "b"
groups = [{ mode = "sequential", gates = ["review"] }]
request = { class = "approval", role = "ops" }
[[transition]]
from = ["b"]
to = "a"
[[transition]]
from = ["a"]
to = "blocked"
[[transition]]
from = ["blocked"]
to = "@prior"
[[transition]]
from = ["b"]
to = "done"
`

func trKernel(t *testing.T, class string) (*Kernel, *fakeDispatcher, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"flow\"\n[items]\nprefix = { thing = \"th\" }\n")
	write(t, filepath.Join(root, "agents.toml"), "[agents.r1]\ncommand = \"claude\"\nmodel = \"m1\"\ntools = [\"Read\"]\n[agents.reviewer]\ncommand = \"claude\"\nmodel = \"m2\"\ntools = [\"Read\"]\n")
	write(t, filepath.Join(root, "skills", "review.md"), "Review the change.\n")
	write(t, filepath.Join(root, "skills", "review-request.md"), "Review the request.\n")
	write(t, filepath.Join(root, "workflows", "flow.toml"), trFlow)
	write(t, filepath.Join(root, RequestsDir, "approval.toml"), "title = \"Approval\"\n"+class+"[roles]\nops = [\"ada@example.com\"]\n")
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	d := &fakeDispatcher{answers: map[string]string{"r1": accept, "reviewer": accept}}
	k.Dispatcher = d
	k.Git = fakeGit{}
	k.Identity = "ada@example.com"
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("ship it")}, "op")
	if err != nil {
		t.Fatal(err)
	}
	return k, d, it.ID
}

func presentAB(t *testing.T, k *Kernel, id string) item.Request {
	t.Helper()
	res, err := k.TransitionAs(context.Background(), id, "b", "op", "s-1")
	if err != nil || res.Moved || res.Request == nil {
		t.Fatalf("presenting a -> b: %+v %v", res, err)
	}
	return *res.Request
}

func answerAs(t *testing.T, k *Kernel, req, option, text string) {
	t.Helper()
	if _, err := k.AnswerRequest(req, option, text, "", "", nil, true, "ada", nil); err != nil {
		t.Fatal(err)
	}
}

func TestTransitionRequestOpensAndHolds(t *testing.T) {
	k, d, id := trKernel(t, "")
	r := presentAB(t, k, id)
	if countKind(t, k, id, gate.KindRun) != 0 || len(d.calls) != 0 {
		t.Fatalf("opening the request ran a gate: %v", d.calls)
	}
	if it, _ := k.Get(id); it.Status != "a" {
		t.Fatalf("the item moved to %s", it.Status)
	}
	row, err := k.Request(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.Blocks || row.Transition == nil || row.Transition.From != "a" || row.Transition.To != "b" || row.Addressee.Role() != "ops" || row.Class != "approval" {
		t.Fatalf("the transition's request row: %+v", row)
	}
	if !strings.Contains(row.Body, `"question":"May this item move from a to b?"`) || !strings.Contains(row.Body, `"id":"approve"`) {
		t.Errorf("body %s", row.Body)
	}
	if u := item.UnplainFields(row.Body); len(u) != 0 {
		t.Errorf("the body satelle writes has unplain fields: %+v", u)
	}
	_, err = k.TransitionAs(context.Background(), id, "b", "op", "s-1")
	var he *RequestHoldError
	if !errors.As(err, &he) || !strings.Contains(err.Error(), r.ID) || !strings.Contains(err.Error(), "role:ops") {
		t.Fatalf("a second presentation: %v", err)
	}
	if n := countKind(t, k, id, item.KindRequestOpened); n != 1 {
		t.Errorf("%d requests opened", n)
	}
}

func TestTransitionRequestAcceptMoves(t *testing.T) {
	k, d, id := trKernel(t, "")
	r := presentAB(t, k, id)
	answerAs(t, k, r.ID, "approve", "")
	res, err := k.TransitionAs(context.Background(), id, "b", "op", "s-1")
	if err != nil || !res.Moved || res.Item.Status != "b" {
		t.Fatalf("after approve: %+v %v", res, err)
	}
	if len(d.calls) != 1 {
		t.Errorf("the transition's gate ran %d times", len(d.calls))
	}
	row, _ := k.Request(r.ID)
	if row.Status != item.RequestStatusActioned {
		t.Errorf("the accepted request is %s, want actioned", row.Status)
	}
	events, _ := k.Ledger.Read(id)
	last, prev := events[len(events)-1], events[len(events)-2]
	if last.Kind != item.KindTransitioned || prev.Kind != item.KindRequestActioned {
		t.Errorf("chain ends %s, %s; want the actioned answer then the move", prev.Kind, last.Kind)
	}
}

func TestTransitionRequestRejectRefuses(t *testing.T) {
	k, d, id := trKernel(t, "")
	r := presentAB(t, k, id)
	answerAs(t, k, r.ID, item.RejectAll, "")
	_, err := k.TransitionAs(context.Background(), id, "b", "op", "s-1")
	var ref *RequestRefusal
	if !errors.As(err, &ref) || ref.Request.ID != r.ID {
		t.Fatalf("after reject all: %v", err)
	}
	for _, want := range []string{r.ID, "answered reject"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q: %v", want, err)
		}
	}
	if it, _ := k.Get(id); it.Status != "a" {
		t.Errorf("a refused request moved the item to %s (a counted round would hold it)", it.Status)
	}
	if len(d.calls) != 0 || countKind(t, k, id, gate.KindRun) != 0 {
		t.Errorf("reject all ran a gate: %v", d.calls)
	}
	if row, _ := k.Request(r.ID); row.Status != item.RequestStatusActioned {
		t.Errorf("the rejected request is %s, want actioned", row.Status)
	}
	if again := presentAB(t, k, id); again.ID == r.ID {
		t.Errorf("the next presentation reused %s", r.ID)
	}
}

func TestTransitionRequestTextAccepts(t *testing.T) {
	k, _, id := trKernel(t, "answer = \"text\"\n")
	r := presentAB(t, k, id)
	answerAs(t, k, r.ID, "", "go ahead")
	if res, err := k.TransitionAs(context.Background(), id, "b", "op", "s-1"); err != nil || !res.Moved {
		t.Fatalf("a text answer: %+v %v", res, err)
	}
}

func TestTransitionRequestEarlierVisitIgnored(t *testing.T) {
	k, _, id := trKernel(t, "")
	r := presentAB(t, k, id)
	answerAs(t, k, r.ID, "approve", "")
	ctx := context.Background()
	if res, err := k.TransitionAs(ctx, id, "b", "op", "s-1"); err != nil || !res.Moved {
		t.Fatalf("a -> b: %+v %v", res, err)
	}
	if res, err := k.TransitionAs(ctx, id, "a", "op", "s-1"); err != nil || !res.Moved {
		t.Fatalf("b -> a: %+v %v", res, err)
	}
	if again := presentAB(t, k, id); again.ID == r.ID {
		t.Errorf("an earlier visit's request %s decided the move", r.ID)
	}
}

func TestTransitionRequestNeedsSessionAndLogin(t *testing.T) {
	k, _, id := trKernel(t, "")
	if _, err := k.Transition(context.Background(), id, "b", "op"); err == nil || !strings.Contains(err.Error(), "name the session") {
		t.Errorf("no session: %v", err)
	}
	k.Identity = ""
	if _, err := k.TransitionAs(context.Background(), id, "b", "op", "s-1"); err == nil || !strings.Contains(err.Error(), "satelle login") {
		t.Errorf("no login: %v", err)
	}
	if n := countKind(t, k, id, item.KindRequestOpened); n != 0 {
		t.Errorf("%d requests opened without a session or login", n)
	}
}

func TestTransitionRequestAmendRefused(t *testing.T) {
	k, _, id := trKernel(t, "")
	r := presentAB(t, k, id)
	_, err := k.AmendRequest(r.ID, `{"question":"Skip the checks?","options":[{"id":"approve"}]}`, "s-1", "op")
	if err == nil || !strings.Contains(err.Error(), "cannot be amended") {
		t.Fatalf("amending a transition's request: %v", err)
	}
	if n := countKind(t, k, id, item.KindRequestAmended); n != 0 {
		t.Errorf("%d amendments appended", n)
	}
}

func TestTransitionRequestAnswerChangedDuringGates(t *testing.T) {
	k, _, id := trKernel(t, "")
	r := presentAB(t, k, id)
	answerAs(t, k, r.ID, "approve", "")
	it, events, err := k.load(id)
	if err != nil {
		t.Fatal(err)
	}
	accepted, ok := latestTransitionRequest(events, "a", "b")
	if !ok {
		t.Fatal("no transition request")
	}
	answerAs(t, k, r.ID, item.RejectAll, "")
	chain, _ := k.Ledger.Read(id)
	err = k.confirmAccepted(it, "b", accepted, chain, "s-1", "op")
	var ref *RequestRefusal
	if !errors.As(err, &ref) || !strings.Contains(err.Error(), "changed while the gates ran") {
		t.Fatalf("a changed answer: %v", err)
	}
	if n := countKind(t, k, id, item.KindRequestActioned); n != 0 {
		t.Errorf("a changed answer was actioned %d times", n)
	}
}

func TestTransitionRequestReviewRejectOpensNothing(t *testing.T) {
	k, d, id := trKernel(t, "[review]\nskill = \"review-request\"\nagent = \"reviewer\"\n")
	d.set("reviewer", reject)
	if _, err := k.TransitionAs(context.Background(), id, "b", "op", "s-1"); err == nil {
		t.Fatal("a rejected review opened the transition's request")
	}
	if n := countKind(t, k, id, item.KindRequestOpened); n != 0 {
		t.Errorf("%d requests opened past a rejecting review", n)
	}
}

func TestValidateTransitionRequest(t *testing.T) {
	for name, tc := range map[string]struct{ request, want string }{
		"undeclared class": {`{ class = "nope", role = "ops" }`, `names class "nope", which is not declared; declared classes: approval`},
		"undeclared role":  {`{ class = "approval", role = "dev" }`, `declares no role "dev"`},
		"to and role":      {`{ class = "approval", role = "ops", to = ["ada@example.com"] }`, "not both"},
		"neither":          {`{ class = "approval" }`, "needs an addressee"},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), ".satelle")
			if err := Init(root); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(root, RequestsDir, "approval.toml"), "title = \"Approval\"\n[roles]\nops = [\"ada@example.com\"]\n")
			write(t, filepath.Join(root, "workflows", "gated.toml"), "[states.a]\nstart = true\n[states.b]\nterminal = true\n[[transition]]\nfrom = [\"a\"]\nto = \"b\"\nrequest = "+tc.request+"\n")
			cfg, err := LoadConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			all := errors.Join(cfg.Problems()...)
			if all == nil || !strings.Contains(all.Error(), "workflow gated: transition a -> b: request") || !strings.Contains(all.Error(), tc.want) {
				t.Errorf("problems: %v", all)
			}
		})
	}
}
