//go:build !windows

package kernel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/item"
)

type fakeGit struct {
	changed, untracked []string
	stat               []gitfacts.FileStat
}

func (fakeGit) Head() (string, error)                           { return "abc123", nil }
func (g fakeGit) ChangedPaths(string) ([]string, error)         { return g.changed, nil }
func (g fakeGit) Untracked() ([]string, error)                  { return g.untracked, nil }
func (fakeGit) Diff(_ string, p []string) (string, error)       { return "diff:" + strings.Join(p, ","), nil }
func (g fakeGit) StatPaths(string) ([]gitfacts.FileStat, error) { return g.stat, nil }
func (fakeGit) Published(string, string) (bool, bool, error)    { return true, true, nil }

type fakeDispatcher struct {
	mu         sync.Mutex
	answers    map[string]string
	calls      []string
	reqs       []agent.Request
	onDispatch func(role agent.Role, req agent.Request)
}

func (f *fakeDispatcher) set(name, text string) { f.mu.Lock(); f.answers[name] = text; f.mu.Unlock() }

func (f *fakeDispatcher) Dispatch(_ context.Context, role agent.Role, req agent.Request) (agent.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, string(role)+":"+req.Binding.Name)
	f.reqs = append(f.reqs, req)
	if f.onDispatch != nil {
		f.onDispatch(role, req)
	}
	text, ok := f.answers[req.Binding.Name]
	if !ok {
		return agent.Result{}, errors.New("no answer")
	}
	return agent.Result{Text: text, TokensIn: 3, TokensOut: 2, Model: req.Binding.Model}, nil
}

const accept, reject = `{"verdict":"accept","notes":"ok"}`, `{"verdict":"reject","notes":"no"}`

func multiState(t *testing.T) (*Kernel, *fakeDispatcher, string) {
	t.Helper()
	repo := t.TempDir()
	root := filepath.Join(repo, ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"flow\"\n[[workflows.rule]]\nworkflow = \"default\"\nkind = \"chore\"\n[items]\nprefix = { thing = \"th\" }\n")
	write(t, filepath.Join(root, "workflows", "default.toml"), "[states.a]\nstart = true\n[states.z]\nterminal = true\n[[transition]]\nfrom = [\"a\"]\nto = \"z\"\n")
	write(t, filepath.Join(root, "agents.toml"), `
[agents.doer]
command = "claude"
model = "big"
tools = ["Read", "Edit", "Bash"]
[agents.r1]
command = "claude"
model = "m1"
tools = ["Read", "Grep"]
[agents.r2]
command = "grok"
model = "m2"
tools = ["Read"]
[agents.r3]
command = "pi"
model = "m3"
tools = ["Read"]
[agents.strict]
command = "claude"
model = "m4"
tools = ["Read"]
`)
	write(t, filepath.Join(root, "skills", "lint.md"), "---\ntype: check\n---\n```sh\ntest -f marker && echo \"lint $SATELLE_ITEM $SATELLE_BASE\"\n```\n")
	write(t, filepath.Join(root, "skills", "review.md"), "Review the change.\n")
	write(t, filepath.Join(root, "skills", "do.md"), "Do the work.\n")
	write(t, filepath.Join(root, "workflows", "flow.toml"), `
[states.open]
start = true
[states.work]
performer = { agent = "doer", skill = "do" }
[states.hold]
park = true
resumes = true
[states.closed]
terminal = true

[gates.lint]
skill = "lint"
[gates.docs]
skill = "review"
agent = "r1"
paths = ["docs/**"]
[gates.review]
skill = "review"
agent = "r1"
paths = ["**/*.go"]
carry = true
[gates.panel]
skill = "review"
panel = ["r1", "r2", "r3"]
combine = "majority"
[gates.strict]
skill = "review"
agent = "strict"

[[transition]]
from = ["open"]
to = "work"
groups = [{ mode = "sequential", gates = ["lint", "docs", "review"] }]
[[transition]]
from = ["work"]
to = "closed"
groups = [{ mode = "sequential", gates = ["review"] }, { mode = "parallel", gates = ["panel", "strict"] }]
[[transition]]
from = ["*"]
to = "hold"
[[transition]]
from = ["hold"]
to = "@prior"
`)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	d := &fakeDispatcher{answers: map[string]string{"r1": accept, "r2": reject, "r3": accept, "strict": reject, "doer": "did it"}}
	k.Dispatcher = d
	k.Git = fakeGit{changed: []string{"src/a.go"}}
	return k, d, repo
}

func gates(r TransitionResult) string {
	var out []string
	for _, g := range r.Gates {
		out = append(out, g.Gate+"="+g.Result)
	}
	return strings.Join(out, " ")
}

func TestMultiStateGates(t *testing.T) {
	k, d, repo := multiState(t)
	ctx := context.Background()
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t"), Body: ptr("b")}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if it.Workflow != "flow" || it.Status != "open" || !strings.HasPrefix(it.ID, "th_") || it.Base != "abc123" {
		t.Fatalf("created %+v", it)
	}
	if chore, _ := k.Create(item.Fields{Kind: ptr("chore"), Title: ptr("c")}, "me"); chore.Workflow != "default" || chore.Status != "a" {
		t.Fatalf("rule selection %+v", chore)
	}

	res, err := k.Transition(ctx, it.ID, "work", "me")
	if err != nil || res.Moved || gates(res) != "lint=reject" || len(d.calls) != 0 {
		t.Fatalf("fail-fast: %v %s %v", err, gates(res), d.calls)
	}
	os.WriteFile(filepath.Join(repo, "marker"), nil, 0o644)
	res, err = k.Transition(ctx, it.ID, "work", "me")
	if err != nil || !res.Moved || gates(res) != "lint=accept docs=skipped review=accept" {
		t.Fatalf("open->work: %v %s", err, gates(res))
	}
	if res.Gates[0].Notes != "lint "+it.ID+" abc123" || res.Gates[2].TokensIn != 3 {
		t.Fatalf("gate details %+v", res.Gates)
	}
	evAfterOpenWork, err := k.Ledger.Read(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	var reviewAt time.Time
	for _, r := range GateRuns(evAfterOpenWork) {
		if r.Transition == "open->work" && r.Gate == "review" && r.Result == gate.Accept {
			reviewAt = r.At
		}
	}
	if reviewAt.IsZero() {
		t.Fatal("open->work review accept has no ledger timestamp")
	}
	wantCarryNote := "reuses accept on open->work at " + reviewAt.UTC().Format(time.RFC3339)

	out, err := k.Perform(ctx, it.ID, "me")
	if err != nil || out.Text != "did it" {
		t.Fatalf("perform %+v %v", out, err)
	}
	runs, _ := k.Cache.Events(it.ID, KindPerformerRun)
	var pr PerformerRun
	if len(runs) != 1 || runs[0].Decode(&pr) != nil || pr.Binding != "doer" || pr.Output == "" {
		t.Fatalf("performer.run %+v", pr)
	}
	if b, _ := k.Ledger.GetBlob(pr.Output); string(b) != "did it" {
		t.Fatal("performer output blob")
	}

	if res, err = k.Transition(ctx, it.ID, "hold", "me"); err != nil || !res.Moved {
		t.Fatalf("park: %v", err)
	}
	if res, err = k.Transition(ctx, it.ID, "open", "me"); err == nil {
		t.Fatal("resumed to a state it was not parked from")
	}
	if res, err = k.Transition(ctx, it.ID, "work", "me"); err != nil || !res.Moved {
		t.Fatalf("resume: %v", err)
	}

	d.calls = nil
	res, err = k.Transition(ctx, it.ID, "closed", "me")
	if err != nil || res.Moved || gates(res) != "review=carried panel=accept strict=reject" {
		t.Fatalf("work->closed 1: %v %s", err, gates(res))
	}
	if res.Gates[0].CarriedFrom == nil || res.Gates[0].CarriedFrom.Transition != "open->work" || !res.Gates[0].CarriedFrom.At.Equal(reviewAt) || res.Gates[0].Notes != wantCarryNote {
		t.Fatalf("work->closed 1 review provenance %+v %q", res.Gates[0].CarriedFrom, res.Gates[0].Notes)
	}
	if len(d.calls) != 4 {
		t.Fatalf("work->closed 1 calls %v", d.calls)
	}
	if len(res.Rejects()) != 1 || !strings.Contains(res.Gates[1].Notes, "2 of 3 accept") {
		t.Fatalf("rejects %+v", res.Gates)
	}
	d.set("strict", accept)
	d.calls = nil
	res, err = k.Transition(ctx, it.ID, "closed", "me")
	if err != nil || !res.Moved || gates(res) != "review=carried panel=accept strict=accept" {
		t.Fatalf("work->closed 2: %v %s", err, gates(res))
	}
	if res.Gates[0].CarriedFrom == nil || res.Gates[0].CarriedFrom.Transition != "open->work" || !res.Gates[0].CarriedFrom.At.Equal(reviewAt) || res.Gates[0].Notes != wantCarryNote {
		t.Fatalf("work->closed 2 review provenance %+v %q", res.Gates[0].CarriedFrom, res.Gates[0].Notes)
	}
	for _, c := range d.calls {
		if c == "judge:r1" {
			continue
		}
		if !strings.HasPrefix(c, "judge:") {
			t.Fatalf("non-judge dispatch %v", d.calls)
		}
	}
	if len(d.calls) != 4 {
		t.Fatalf("calls %v", d.calls)
	}
	recorded, _ := k.Cache.Events(it.ID, gate.KindRun)
	if len(recorded) != 10 {
		t.Fatalf("gate.run events: %d", len(recorded))
	}
	if err := k.Ledger.Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestSeatsAttachmentsTasks(t *testing.T) {
	k, _, _ := multiState(t)
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	s, err := k.Seat(it.ID, "sess1", "local:/w", "", "me")
	if err != nil || s.Base != "abc123" {
		t.Fatalf("seat %+v %v", s, err)
	}
	if _, err := k.Seat(it.ID, "sess1", "mars", "", "me"); err == nil {
		t.Fatal("bad location accepted")
	}
	if seats, _ := k.Cache.Seats("sess1", ""); len(seats) != 1 {
		t.Fatalf("seats %+v", seats)
	}
	if err := k.Release(it.ID, "sess1", "me"); err != nil {
		t.Fatal(err)
	}
	if err := k.Release(it.ID, "sess1", "me"); err == nil {
		t.Fatal("double release")
	}
	a, err := k.Attach(it.ID, "plan.md", []byte("# plan"), "text/markdown", "me")
	if err != nil || a.Size != 6 {
		t.Fatalf("attach %+v %v", a, err)
	}
	if atts, _ := k.Cache.Attachments(it.ID); len(atts) != 1 || atts[0].SHA256 != a.SHA256 {
		t.Fatalf("attachments %+v", atts)
	}

	task, err := k.Create(item.Fields{Kind: ptr("task"), Title: ptr("sweep"), Inputs: &item.Selection{Kind: "thing", Status: "open"}}, "me")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("u")}, "me")
	exec, run, err := k.TaskRun(task.ID, "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if exec.Kind != ExecutionKind || exec.Parent != task.ID || strings.Join(run.Inputs, ",") != it.ID+","+other.ID {
		t.Fatalf("task run %+v %v", exec, run.Inputs)
	}
	if run.BaseRef != "" || exec.Base != "abc123" {
		t.Fatalf("with a git that knows no branch: base %q, base_ref %q", exec.Base, run.BaseRef)
	}
	ev, _ := k.Cache.Events(exec.ID, KindTaskRun)
	var rec TaskRunRecord
	if len(ev) != 1 || ev[0].Decode(&rec) != nil || len(rec.Inputs) != 2 {
		t.Fatalf("task.run %+v", rec)
	}
	if _, _, err := k.TaskRun(it.ID, "", "me"); err == nil {
		t.Fatal("item without inputs ran as a task")
	}
	if ids, err := k.TaskInputs(task.ID); err != nil || strings.Join(ids, ",") != strings.Join(run.Inputs, ",") {
		t.Fatalf("TaskInputs = %v, %v; the run recorded %v", ids, err, run.Inputs)
	}
	if _, err := k.TaskInputs(it.ID); err == nil || !strings.Contains(err.Error(), "names no input selection") {
		t.Fatalf("TaskInputs of an item with no selection = %v", err)
	}
}

func capped(t *testing.T, hold string) (*Kernel, *fakeDispatcher) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"capped\"\n[items]\nprefix = { thing = \"th\" }\n")
	write(t, filepath.Join(root, "agents.toml"), `
[agents.doer]
command = "claude"
model = "big"
tools = ["Read", "Edit", "Bash"]
[agents.r1]
command = "claude"
model = "m1"
tools = ["Read"]
[agents.r2]
command = "grok"
model = "m2"
tools = ["Read"]
[agents.strict]
command = "claude"
model = "m4"
tools = ["Read"]
`)
	write(t, filepath.Join(root, "skills", "review.md"), "Review the change.\n")
	write(t, filepath.Join(root, "skills", "do.md"), "Do the work.\n")
	write(t, filepath.Join(root, "workflows", "capped.toml"), `
[states.a]
start = true
performer = { agent = "doer", skill = "do" }
`+hold+`
[states.held]
park = true
resumes = true
[states.blk]
park = true
resumes = true
[states.z]
terminal = true

[gates.scope]
skill = "review"
agent = "r1"
[gates.review]
skill = "review"
panel = ["r1", "r2"]
combine = "all"
[gates.strict]
skill = "review"
agent = "strict"

[[transition]]
from = ["a"]
to = "z"
groups = [{ mode = "sequential", gates = ["scope", "review"] }]
[[transition]]
from = ["a"]
to = "held"
[[transition]]
from = ["held"]
to = "@prior"
[[transition]]
from = ["a"]
to = "blk"
groups = [{ mode = "sequential", gates = ["strict"] }]
[[transition]]
from = ["blk"]
to = "@prior"
`)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	d := &fakeDispatcher{answers: map[string]string{
		"r1": accept, "r2": `{"verdict":"reject","notes":"edge case","class":"AC3"}`, "strict": reject, "doer": "did it",
	}}
	k.Dispatcher = d
	k.Git = fakeGit{changed: []string{"src/a.go"}}
	return k, d
}

const capTwo = "hold = { rounds = 2, to = \"held\" }"

func lastMove(t *testing.T, k *Kernel, id string) item.Move {
	t.Helper()
	ev, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(ev) - 1; i >= 0; i-- {
		var m item.Move
		if ev[i].Kind == item.KindTransitioned && ev[i].Decode(&m) == nil {
			return m
		}
	}
	return item.Move{}
}

func performs(d *fakeDispatcher) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, c := range d.calls {
		if strings.HasPrefix(c, string(agent.Perform)+":") {
			n++
		}
	}
	return n
}

func TestHoldAfterRoundCap(t *testing.T) {
	k, d := capped(t, capTwo)
	ctx := context.Background()
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	if err != nil {
		t.Fatal(err)
	}
	res, err := k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Moved || res.Held != nil || res.Item.Status != "a" {
		t.Fatalf("round 1: %v moved=%v held=%+v status=%s", err, res.Moved, res.Held, res.Item.Status)
	}
	res, err = k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Moved || res.Held == nil || res.Item.Status != "held" {
		t.Fatalf("round 2: %v moved=%v held=%+v status=%s", err, res.Moved, res.Held, res.Item.Status)
	}
	if m := lastMove(t, k, it.ID); m.From != "a" || m.To != "held" || m.Hold == nil || m.Hold.Rounds != 2 {
		t.Fatalf("last move %+v", m)
	}
	if got, _ := k.Get(it.ID); got.Status != "held" {
		t.Fatalf("folded status %q", got.Status)
	}
	before := performs(d)
	if _, err := k.Perform(ctx, it.ID, "me"); err == nil {
		t.Fatal("a held item was performed")
	}
	if performs(d) != before {
		t.Fatal("a perform dispatch reached the performer of a held item")
	}

	other, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("u")}, "me")
	dr, err := k.Drive(ctx, other.ID, "me")
	if err != nil || dr.Verdict != VerdictReject || dr.Item.Status != "a" || strings.Contains(dr.Notes, "held") {
		t.Fatalf("drive 1: %v %+v", err, dr)
	}
	dr, err = k.Drive(ctx, other.ID, "me")
	if err != nil || dr.Verdict != VerdictReject || dr.Item.Status != "held" || dr.Notes != "a held at held after 2 rounds" {
		t.Fatalf("drive 2: %v %+v", err, dr)
	}

	if res, err = k.Transition(ctx, it.ID, "a", "me"); err != nil || !res.Moved {
		t.Fatalf("resume: %v %+v", err, res)
	}
	res, err = k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Held != nil || res.Item.Status != "a" {
		t.Fatalf("after resume: %v held=%+v status=%s", err, res.Held, res.Item.Status)
	}
	if h, err := k.HoldOf(it.ID); err != nil || h != nil {
		t.Fatalf("HoldOf after resume: %+v %v", h, err)
	}
}

func TestNoHoldWithoutCap(t *testing.T) {
	k, _ := capped(t, "")
	ctx := context.Background()
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	for i := range 5 {
		res, err := k.Transition(ctx, it.ID, "z", "me")
		if err != nil || res.Moved || res.Held != nil || res.Item.Status != "a" {
			t.Fatalf("round %d: %v held=%+v status=%s", i+1, err, res.Held, res.Item.Status)
		}
	}
}

func TestParkRejectsDoNotCount(t *testing.T) {
	k, _ := capped(t, capTwo)
	ctx := context.Background()
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	for i := range 3 {
		res, err := k.Transition(ctx, it.ID, "blk", "me")
		if err != nil || res.Moved || res.Held != nil {
			t.Fatalf("park request %d: %v %+v", i+1, err, res)
		}
	}
	res, err := k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Held != nil || res.Item.Status != "a" {
		t.Fatalf("first counted round held: %v %+v", err, res.Held)
	}
	res, err = k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Held == nil || res.Item.Status != "held" {
		t.Fatalf("second counted round: %v held=%+v status=%s", err, res.Held, res.Item.Status)
	}
}

func TestHoldNamesDissent(t *testing.T) {
	k, _ := capped(t, capTwo)
	ctx := context.Background()
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	k.Transition(ctx, it.ID, "z", "me")
	res, err := k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Held == nil {
		t.Fatalf("not held: %v %+v", err, res)
	}
	want := item.Hold{
		State: "a", Rounds: 2,
		Dissent:  []item.Dissent{{Gate: "review", Binding: "r2", Rejected: 2, Class: "AC3", ClassRounds: 2}},
		Accepted: []string{"scope/r1", "review/r1"},
	}
	if !reflect.DeepEqual(*res.Held, want) {
		t.Fatalf("hold %+v, want %+v", *res.Held, want)
	}
	got, err := k.HoldOf(it.ID)
	if err != nil || got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("HoldOf %+v %v", got, err)
	}
}

func TestHoldOfClasses(t *testing.T) {
	round := func(cls ...string) attempt {
		a := attempt{ID: "x"}
		for i, c := range cls {
			a.Results = append(a.Results, gate.Result{Transition: "a->z", Gate: "g" + strconv.Itoa(i), Binding: "j", Result: gate.Reject, Class: c})
		}
		return a
	}
	h := holdOf("a", []attempt{round("AC1", "AC1", ""), round("AC3", "AC3", ""), round("AC3", "", "")})
	want := []item.Dissent{
		{Gate: "g0", Binding: "j", Rejected: 3, Class: "AC3", ClassRounds: 2},
		{Gate: "g1", Binding: "j", Rejected: 3, Class: "AC3", ClassRounds: 1},
		{Gate: "g2", Binding: "j", Rejected: 3, Class: unclassified, ClassRounds: 3},
	}
	if !reflect.DeepEqual(h.Dissent, want) || len(h.Accepted) != 0 {
		t.Fatalf("dissent %+v", h)
	}
}

func TestReplanReplacesJudgedPlan(t *testing.T) {
	k, d := capped(t, "")
	ctx := context.Background()
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	d.set("doer", `{"artifact":{"name":"plan","type":"plan","body":"# Plan\nPLAN-ROUND-ONE\n"}}`)
	if _, err := k.Perform(ctx, it.ID, "me"); err != nil {
		t.Fatal(err)
	}
	atts, _ := k.Cache.Attachments(it.ID)
	if len(atts) != 1 {
		t.Fatalf("attachments %+v", atts)
	}
	first := atts[0].SHA256
	if res, _ := k.Transition(ctx, it.ID, "z", "me"); res.Moved {
		t.Fatal("round 1 moved")
	}
	answer := `{"artifact":{"name":"plan","type":"plan","body":"# Plan\nPLAN-ROUND-TWO\n"},"answers":[{"gate":"review","binding":"r2","answer":"adopted","evidence":"rewrote AC3"}]}`
	d.set("doer", answer)
	if _, err := k.Perform(ctx, it.ID, "me"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.reqs = nil
	plans := map[string]string{}
	d.onDispatch = func(_ agent.Role, req agent.Request) {
		b, _ := os.ReadFile(filepath.Join(folderOf(req.Prompt), "attachments", "plan"))
		plans[req.Binding.Name] = string(b)
	}
	d.mu.Unlock()
	k.Transition(ctx, it.ID, "z", "me")
	if len(d.reqs) == 0 {
		t.Fatal("no judge was asked")
	}
	for _, r := range d.reqs {
		if p := plans[r.Binding.Name]; !strings.Contains(p, "PLAN-ROUND-TWO") || strings.Contains(p, "PLAN-ROUND-ONE") || strings.Contains(r.Prompt, "PLAN-ROUND-ONE") {
			t.Fatalf("judge %s is not pointed to only the newest plan: %q\n%s", r.Binding.Name, p, r.Prompt)
		}
	}
	if _, body, err := k.AttachmentBody(it.ID, "plan", first); err != nil || !strings.Contains(string(body), "PLAN-ROUND-ONE") {
		t.Fatalf("round-one plan not kept on the ledger: %q %v", body, err)
	}
	runs, _ := k.Cache.Events(it.ID, KindPerformerRun)
	var pr PerformerRun
	if len(runs) != 2 || runs[1].Decode(&pr) != nil {
		t.Fatalf("performer runs %d", len(runs))
	}
	if b, _ := k.Ledger.GetBlob(pr.Output); !strings.Contains(string(b), `"answers":[{"gate":"review"`) {
		t.Fatalf("answers not on the ledger: %s", b)
	}
}

func TestHoldOnOperatorState(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"ops\"\n[items]\nprefix = { thing = \"th\" }\n")
	write(t, filepath.Join(root, "agents.toml"), "[agents.r1]\ncommand = \"claude\"\nmodel = \"m1\"\ntools = [\"Read\"]\n")
	write(t, filepath.Join(root, "skills", "review.md"), "Review the change.\n")
	write(t, filepath.Join(root, "workflows", "ops.toml"), `
[states.a]
start = true
[states.deploy]
performer = { operator = "deploy-record" }
hold = { rounds = 2, to = "held" }
[states.held]
park = true
resumes = true
[states.done]
terminal = true

[gates.review]
skill = "review"
agent = "r1"

[[transition]]
from = ["a"]
to = "deploy"
[[transition]]
from = ["deploy"]
to = "done"
groups = [{ mode = "sequential", gates = ["review"] }]
[[transition]]
from = ["deploy"]
to = "held"
[[transition]]
from = ["held"]
to = "@prior"
`)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	d := &fakeDispatcher{answers: map[string]string{"r1": reject}}
	k.Dispatcher = d
	k.Git = fakeGit{}
	ctx := context.Background()
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("ship")}, "op")
	if res, err := k.Transition(ctx, it.ID, "deploy", "op"); err != nil || !res.Moved {
		t.Fatalf("into deploy: %v", err)
	}
	for i := range 3 {
		res, err := k.Transition(ctx, it.ID, "done", "op")
		var oe *OperatorRecordError
		if !errors.As(err, &oe) || res.Held != nil {
			t.Fatalf("refusal %d: %v %+v", i+1, err, res.Held)
		}
	}
	if got, _ := k.Get(it.ID); got.Status != "deploy" || len(d.calls) != 0 {
		t.Fatalf("refusals counted or judged: %s %v", got.Status, d.calls)
	}
	if _, err := k.RecordOperator(it.ID, "", []byte("deployed"), "", "bob", ""); err != nil {
		t.Fatal(err)
	}
	if res, err := k.Transition(ctx, it.ID, "done", "op"); err != nil || res.Held != nil || res.Item.Status != "deploy" {
		t.Fatalf("round 1: %v %+v", err, res.Held)
	}
	res, err := k.Transition(ctx, it.ID, "done", "op")
	if err != nil || res.Held == nil || res.Item.Status != "held" || res.Held.Rounds != 2 {
		t.Fatalf("round 2: %v held=%+v status=%s", err, res.Held, res.Item.Status)
	}
}

func TestDispatchErrorRefusesButIsNotARound(t *testing.T) {
	k, d := capped(t, capTwo)
	d.mu.Lock()
	delete(d.answers, "r1")
	d.mu.Unlock()
	ctx := context.Background()
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	for i := range 3 {
		res, err := k.Transition(ctx, it.ID, "z", "me")
		if err != nil || res.Moved || res.Held != nil || res.Item.Status != "a" {
			t.Fatalf("attempt %d: %v moved=%v held=%+v status=%s", i+1, err, res.Moved, res.Held, res.Item.Status)
		}
		if len(res.Rejects()) != 0 || len(res.Errors()) != 1 || res.Errors()[0].Gate != "scope" {
			t.Fatalf("attempt %d: rejects %+v errors %+v", i+1, res.Rejects(), res.Errors())
		}
	}
	ev, err := k.Ledger.Read(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	var recorded []string
	for _, e := range ev {
		var r gate.Result
		if e.Kind == gate.KindRun && e.Decode(&r) == nil {
			recorded = append(recorded, r.Gate+"="+r.Result)
		}
	}
	if strings.Join(recorded, " ") != "scope=error scope=error scope=error" {
		t.Fatalf("recorded %v", recorded)
	}
	if h, err := k.HoldOf(it.ID); err != nil || h != nil {
		t.Fatalf("error-only attempts hold: %+v %v", h, err)
	}
	dr, err := k.Drive(ctx, it.ID, "me")
	if err != nil || dr.Verdict != VerdictReject || !strings.Contains(dr.Notes, "scope: error: r1 (model ") ||
		!strings.Contains(dr.Notes, "no fallback stands in: dispatch failed: no answer") || !strings.Contains(dr.Notes, "fix:") {
		t.Fatalf("drive: %v %+v", err, dr)
	}
}

func TestJudgeDispatchLogsUnderRuntime(t *testing.T) {
	k, d := capped(t, "")
	if want := filepath.Join(outsideRuntime(t, k.Root), "logs"); k.Logs != want {
		t.Fatalf("Logs %q, want %q", k.Logs, want)
	}
	it, _ := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	if _, err := k.Transition(context.Background(), it.ID, "z", "me"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.reqs) == 0 {
		t.Fatal("no judge dispatched")
	}
	for _, r := range d.reqs {
		if !strings.HasPrefix(r.Log, filepath.Join(k.Logs, "dispatch", "dispatch-"+r.Binding.Name+"-")) || !strings.HasSuffix(r.Log, "-"+it.ID+".log") {
			t.Errorf("%s logs to %q", r.Binding.Name, r.Log)
		}
	}
}

func TestReselect(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"wa\"\n[[workflows.rule]]\nworkflow = \"wb\"\ntag = \"b\"\n")
	write(t, filepath.Join(root, "skills", "no.md"), "---\ntype: check\n---\n```sh\nexit 1\n```\n")
	write(t, filepath.Join(root, "workflows", "wa.toml"), `
[states.a0]
start = true
[states.a1]
[states.a2]
terminal = true
[gates.no]
skill = "no"
[[transition]]
from = ["a0"]
to = "a1"
[[transition]]
from = ["a0"]
to = "a2"
groups = [{ gates = ["no"] }]
`)
	write(t, filepath.Join(root, "workflows", "wb.toml"), "[states.b0]\nstart = true\n[states.b5]\n[states.b9]\nterminal = true\n[[transition]]\nfrom = [\"b0\"]\nto = \"b5\"\n[[transition]]\nfrom = [\"b0\"]\nto = \"b9\"\n")
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	k.Git = fakeGit{}
	ctx := context.Background()
	story := func(tagged bool, move string) item.Item {
		t.Helper()
		f := item.Fields{Kind: ptr("story"), Title: ptr("s")}
		it := mustCreate(t, k, f)
		if it.Workflow != "wa" || it.Status != "a0" {
			t.Fatalf("created at %s/%s", it.Workflow, it.Status)
		}
		if move != "" {
			if _, err := k.Transition(ctx, it.ID, move, "me"); err != nil {
				t.Fatal(err)
			}
		}
		if tagged {
			if _, err := k.Update(it.ID, item.Fields{Tags: &[]string{"b"}}, "me"); err != nil {
				t.Fatal(err)
			}
		}
		got, err := k.Get(it.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	chain := func(id string) []string {
		t.Helper()
		evs, err := k.Ledger.Read(id)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range evs {
			out = append(out, e.Kind+" "+string(e.Payload))
		}
		return out
	}
	refused := func(name string, it item.Item, want string, sentinel bool, wantMsg string) {
		t.Helper()
		before := chain(it.ID)
		_, released, err := k.Reselect(it.ID, want, "me")
		if err == nil {
			t.Fatalf("%s: reselect to %s was not refused", name, want)
		}
		if len(released) != 0 {
			t.Errorf("%s: the refused reselect released %v", name, released)
		}
		if errors.Is(err, ErrKeepsWorkflow) != sentinel {
			t.Errorf("%s: errors.Is(ErrKeepsWorkflow) = %v, want %v (%v)", name, !sentinel, sentinel, err)
		}
		if !strings.Contains(err.Error(), wantMsg) {
			t.Errorf("%s: error %q does not name %q", name, err, wantMsg)
		}
		if after := chain(it.ID); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: the refused reselect changed the chain:\n%v\n->\n%v", name, before, after)
		}
	}

	u := story(true, "")
	before := chain(u.ID)
	got, released, err := k.Reselect(u.ID, "wb", "me")
	if err != nil {
		t.Fatal(err)
	}
	if len(released) != 0 {
		t.Errorf("a start-state reselect released %v", released)
	}
	if got.ID != u.ID || got.Workflow != "wb" || got.Status != "b0" {
		t.Fatalf("reselected to %s %s/%s", got.ID, got.Workflow, got.Status)
	}
	after := chain(u.ID)
	if len(after) != len(before)+2 || !reflect.DeepEqual(after[:len(before)], before) {
		t.Fatalf("chain:\n%v\n->\n%v", before, after)
	}
	if want := []string{item.KindUpdated + ` {"workflow":"wb"}`, item.KindTransitioned + ` {"from":"a0","to":"b0"}`}; !reflect.DeepEqual(after[len(before):], want) {
		t.Errorf("reselect wrote %v, want %v", after[len(before):], want)
	}
	for _, e := range after {
		if strings.HasPrefix(e, gate.KindRun) {
			t.Errorf("reselect ran a gate: %s", e)
		}
	}

	refused("moved", story(true, "a1"), "wb", true, "was moved by workflow wa (a0 -> a1)")
	judged := story(false, "a2")
	if judged.Status != "a0" {
		t.Fatalf("the gated present moved the story to %s", judged.Status)
	}
	if runs := len(chain(judged.ID)); runs < 2 {
		t.Fatalf("the rejected present left no gate run")
	}
	if _, err := k.Update(judged.ID, item.Fields{Tags: &[]string{"b"}}, "me"); err != nil {
		t.Fatal(err)
	}
	refused("judged", judged, "wb", true, "has a gate run under workflow wa")
	refused("untagged", story(false, ""), "wb", false, "the repo's rules select wa")
	refused("untagged moved", story(false, "a1"), "wb", false, "the repo's rules select wa")
	refused("already", story(false, ""), "wa", false, "is already under workflow wa")
	refused("unknown", story(true, ""), "wc", false, "workflow wc does not exist")
	plain := story(true, "")
	if _, err := k.Update(plain.ID, item.Fields{Workflow: ptr("wb")}, "me"); err == nil {
		t.Error("Update changed an item's workflow")
	}

	appendEv := func(id, kind, actor string, payload any) {
		t.Helper()
		if _, err := k.Ledger.Append(id, kind, actor, payload); err != nil {
			t.Fatal(err)
		}
	}
	migrated := func(state, placer string) item.Item {
		t.Helper()
		it := story(true, "")
		appendEv(it.ID, item.KindUpdated, "satelle-server", map[string]string{"moved_state": state})
		appendEv(it.ID, item.KindUpdated, placer, map[string]string{"workflow": "wa"})
		appendEv(it.ID, item.KindTransitioned, placer, item.Move{From: "a0", To: "a0"})
		return it
	}
	reselected := func(name string, it item.Item, wantStatus string, terminal bool, wantReleased []string) []string {
		t.Helper()
		before := chain(it.ID)
		got, released, err := k.Reselect(it.ID, "wb", "me")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Workflow != "wb" || got.Status != wantStatus {
			t.Errorf("%s: reselected to %s/%s, want wb/%s", name, got.Workflow, got.Status, wantStatus)
		}
		if !reflect.DeepEqual(released, wantReleased) {
			t.Errorf("%s: released %v, want %v", name, released, wantReleased)
		}
		after := chain(it.ID)
		if !reflect.DeepEqual(after[:len(before)], before) {
			t.Fatalf("%s: reselect rewrote the chain", name)
		}
		written := after[len(before):]
		mark := ""
		if terminal {
			mark = `,"terminal":true`
		}
		if want := []string{item.KindUpdated + ` {"workflow":"wb"}`, item.KindTransitioned + ` {"from":"a0","to":"` + wantStatus + `"` + mark + `}`}; len(written) < 2 || !reflect.DeepEqual(written[:2], want) {
			t.Errorf("%s: reselect wrote %v, want it to start %v", name, written, want)
		}
		for _, e := range written {
			if strings.HasPrefix(e, gate.KindRun) {
				t.Errorf("%s: reselect ran a gate: %s", name, e)
			}
		}
		return written
	}
	if w := reselected("moved_state the workflow has", migrated("b5", item.PlacementActor), "b5", false, nil); len(w) != 2 {
		t.Errorf("a non-terminal landing wrote %v", w)
	}
	if w := reselected("moved_state the workflow lacks", migrated("nowhere", item.PlacementActor), "b0", false, nil); len(w) != 2 {
		t.Errorf("a start-state landing wrote %v", w)
	}

	seated := migrated("b9", item.PlacementActor)
	appendEv(seated.ID, item.KindSeatBound, "me", item.Seat{Session: "s-mig", Location: "local:x"})
	w := reselected("terminal moved_state", seated, "b9", true, []string{"s-mig"})
	if want := item.KindSeatReleased + ` {"session":"s-mig"}`; len(w) != 3 || w[2] != want {
		t.Errorf("a terminal landing wrote %v, want it to end %s", w, want)
	}
	evs, err := k.Ledger.Read(seated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if last := evs[len(evs)-1]; last.Actor != "me" {
		t.Errorf("the seat was released by %q, want the caller", last.Actor)
	}
	if seats := item.FoldSeats(evs); len(seats) != 0 {
		t.Errorf("a terminal landing left seats %v", seats)
	}

	userMoved := migrated("b5", item.PlacementActor)
	if _, err := k.Transition(ctx, userMoved.ID, "a1", "me"); err != nil {
		t.Fatal(err)
	}
	refused("migrated then moved", userMoved, "wb", true, "was moved by workflow wa (a0 -> a1)")
	refused("placed by another actor", migrated("b5", "me"), "wb", true, "was moved by workflow wa (a0 -> a0)")
	gated := migrated("b5", item.PlacementActor)
	if _, err := k.Transition(ctx, gated.ID, "a2", "me"); err != nil {
		t.Fatal(err)
	}
	refused("migrated then judged", gated, "wb", true, "has a gate run under workflow wa")

	sourced := func(state string) item.Item {
		t.Helper()
		it := story(true, "")
		appendEv(it.ID, item.KindTransitioned, "src-session", item.Move{From: "a0", To: "a1"})
		appendEv(it.ID, gate.KindRun, "src-session", gate.Result{Gate: "no", Result: gate.Reject})
		appendEv(it.ID, item.KindUpdated, "satelle-server", map[string]string{"moved_state": state})
		appendEv(it.ID, item.KindUpdated, item.PlacementActor, map[string]string{"workflow": "wa"})
		appendEv(it.ID, item.KindTransitioned, item.PlacementActor, item.Move{From: "a1", To: "a0"})
		return it
	}
	reselected("source history, moved_state the workflow has", sourced("b5"), "b5", false, nil)
	reselected("source history, moved_state the workflow lacks", sourced("nowhere"), "b0", false, nil)

	srcMoved := sourced("b5")
	if _, err := k.Transition(ctx, srcMoved.ID, "a1", "me"); err != nil {
		t.Fatal(err)
	}
	refused("source history then moved", srcMoved, "wb", true, "was moved by workflow wa (a0 -> a1)")
	srcGated := sourced("b5")
	if _, err := k.Transition(ctx, srcGated.ID, "a2", "me"); err != nil {
		t.Fatal(err)
	}
	refused("source history then judged", srcGated, "wb", true, "has a gate run under workflow wa")

	twice := sourced("b5")
	appendEv(twice.ID, item.KindTransitioned, "user", item.Move{From: "a0", To: "a1"})
	appendEv(twice.ID, item.KindUpdated, "satelle-server", map[string]string{"moved_state": "b5"})
	appendEv(twice.ID, item.KindUpdated, item.PlacementActor, map[string]string{"workflow": "wa"})
	appendEv(twice.ID, item.KindTransitioned, item.PlacementActor, item.Move{From: "a1", To: "a0"})
	reselected("migrated twice", twice, "b5", false, nil)
}
