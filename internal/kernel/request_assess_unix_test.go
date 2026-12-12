//go:build !windows

package kernel

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const riskyAccept = "[accept]\nlow = [\"person\", \"relayed\", \"independent\"]\nmedium = [\"person\", \"relayed\"]\nhigh = [\"person\"]\n"

const riskAgents = `
[agents.judge]
command = "claude"
model = "m-judge"
tools = ["Read"]
[agents.a]
command = "claude"
model = "m-a"
tools = ["Read"]
[agents.b]
command = "claude"
model = "m-b"
tools = ["Read"]
`

func riskRoot(t *testing.T, class string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, AgentsFile), riskAgents)
	write(t, filepath.Join(root, "skills", "assess-risk.md"), "Assess the request's risk.\n")
	write(t, filepath.Join(root, RequestsDir, "risky.toml"), "title = \"Risky\"\n"+class)
	return root
}

func riskKernel(t *testing.T, assess string, d agent.Dispatcher) (*Kernel, string) {
	t.Helper()
	k, err := Open(Options{Root: riskRoot(t, riskyAccept+"[assess]\n"+assess), Runtime: outsideRuntime(t, riskRoot(t, riskyAccept+"[assess]\n"+assess))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Dispatcher = d
	k.Git = fakeGit{}
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("needs a rating"), Criteria: &[]string{"c"}}, "me")
	if err != nil {
		t.Fatal(err)
	}
	return k, it.ID
}

func lastAssessed(t *testing.T, k *Kernel, id string) (item.RequestAssessed, int) {
	t.Helper()
	events, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	var p item.RequestAssessed
	n := 0
	for _, e := range events {
		if e.Kind == item.KindRequestAssessed {
			n++
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				t.Fatal(err)
			}
		}
	}
	return p, n
}

func openRisky(t *testing.T, k *Kernel, id string) (item.Request, Assessment) {
	t.Helper()
	r, a, err := k.OpenRequestAssessed(context.Background(), id, "risky", "Ship the docs fix?", []string{"ada@example.com"}, "", "s-1", "me")
	if err != nil {
		t.Fatalf("opening failed because of the gate: %v", err)
	}
	return r, a
}

func TestAssessGateRecordsTheVerdictsRisk(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"judge": `{"verdict":"accept","notes":"routine","class":"low"}`}}
	k, id := riskKernel(t, "skill = \"assess-risk\"\nagent = \"judge\"\n", d)
	r, a := openRisky(t, k, id)
	if !a.Ran || !a.Recorded || a.Risk != item.RiskLow {
		t.Fatalf("assessment %+v", a)
	}
	events, _ := k.Ledger.Read(id)
	if last := events[len(events)-1]; last.Kind != item.KindRequestAssessed {
		t.Fatalf("the chain's last event is %s", last.Kind)
	}
	p, n := lastAssessed(t, k, id)
	if n != 1 || p.Request != r.ID || p.By != item.AssessedByGate || p.Risk != item.RiskLow || p.Reason != "routine" ||
		p.Binding != "judge" || p.Skill != "assess-risk" || p.Model != "m-judge" || p.Session != "" ||
		strings.Join(p.Accept, ",") != "person,relayed,independent" {
		t.Errorf("request.assessed %+v", p)
	}
	row, err := k.Request(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Risk != item.RiskLow || row.RiskBy != item.AssessedByGate || row.RiskReason != "routine" || strings.Join(row.Accept, ",") != "person,relayed,independent" {
		t.Errorf("row %+v", row)
	}
	if strings.Join(r.Accept, ",") != "person,relayed,independent" {
		t.Errorf("OpenRequestAssessed returned accept %v", r.Accept)
	}
	if len(d.calls) != 1 || d.calls[0] != string(agent.Judge)+":judge" {
		t.Fatalf("dispatched %v", d.calls)
	}
	if tg := d.reqs[0].Target; tg == nil || tg.Worktree == "" || tg.Scratch == "" || tg.Worktree == tg.Scratch || d.reqs[0].Dir != tg.Worktree {
		t.Errorf("the assessor was not dispatched as a confined target: %+v", tg)
	} else if _, err := os.Stat(tg.Worktree); !os.IsNotExist(err) {
		t.Errorf("the assessor's empty work tree %s outlived the run: %v", tg.Worktree, err)
	}
	prompt := d.reqs[0].Prompt
	if !strings.HasPrefix(prompt, "Assess the risk of request "+r.ID+" (class risky) on item "+id+", opened by session s-1.") ||
		!strings.Contains(prompt, "Ship the docs fix?") || strings.Contains(prompt, "moving from") {
		t.Errorf("prompt %q", prompt)
	}
}

type blockingDispatcher struct{}

func (blockingDispatcher) Dispatch(ctx context.Context, _ agent.Role, _ agent.Request) (agent.Result, error) {
	<-ctx.Done()
	return agent.Result{}, ctx.Err()
}

func TestAssessGateFailuresLeaveTheRequestHigh(t *testing.T) {
	for name, tc := range map[string]struct {
		answer, assess string
		d              agent.Dispatcher
		why            string
	}{
		"reject":         {answer: `{"verdict":"reject","notes":"risky"}`, why: "result was reject"},
		"dispatch error": {why: "dispatch failed"},
		"not a risk":     {answer: `{"verdict":"accept","notes":"x","class":"severe"}`, why: `class "severe" is not a risk`},
		"no class":       {answer: `{"verdict":"accept","notes":"x"}`, why: `class "" is not a risk`},
		"timeout":        {assess: "timeout = \"50ms\"\n", d: blockingDispatcher{}, why: "timed out after 50ms"},
	} {
		t.Run(name, func(t *testing.T) {
			d := tc.d
			if d == nil {
				f := &fakeDispatcher{answers: map[string]string{}}
				if tc.answer != "" {
					f.set("judge", tc.answer)
				}
				d = f
			}
			k, id := riskKernel(t, "skill = \"assess-risk\"\nagent = \"judge\"\n"+tc.assess, d)
			r, a := openRisky(t, k, id)
			if !a.Ran || a.Recorded || !strings.Contains(a.Why, tc.why) {
				t.Errorf("assessment %+v, want why %q", a, tc.why)
			}
			if _, n := lastAssessed(t, k, id); n != 0 {
				t.Errorf("%d request.assessed appended", n)
			}
			row, err := k.Request(r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !row.Open() || row.Risk != "" || row.CurrentRisk() != item.RiskHigh || strings.Join(row.Accept, ",") != "person" {
				t.Errorf("row %+v", row)
			}
		})
	}
}

func TestAssessPanelTakesTheHighestAcceptedRisk(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{
		"a": `{"verdict":"accept","notes":"fine","class":"low"}`,
		"b": `{"verdict":"accept","notes":"careful","class":"medium"}`,
	}}
	k, id := riskKernel(t, "skill = \"assess-risk\"\npanel = [\"a\", \"b\"]\n", d)
	_, a := openRisky(t, k, id)
	p, n := lastAssessed(t, k, id)
	if !a.Recorded || n != 1 || p.Risk != item.RiskMedium || p.Binding != "a,b" || p.Model != "m-a,m-b" || strings.Join(p.Accept, ",") != "person,relayed" {
		t.Errorf("assessment %+v, event %+v", a, p)
	}
}

func TestAssessIgnoresAReviewPanelOfTheSameName(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{
		"judge": `{"verdict":"accept","notes":"ok","class":"low"}`,
		"a":     `{"verdict":"accept","notes":"ok","class":"low"}`,
		"b":     `{"verdict":"accept","notes":"ok","class":"low"}`,
	}}
	k, id := riskKernel(t, "skill = \"assess-risk\"\nagent = \"judge\"\n", d)
	k.Settings.Review = workflow.Review{TierTag: "risk", Panels: map[string]map[string][]string{assessGateName: {"hot": {"a", "b"}}}}
	if _, err := k.Update(id, item.Fields{Tags: &[]string{"risk:hot"}}, "me"); err != nil {
		t.Fatal(err)
	}
	if _, a := openRisky(t, k, id); !a.Recorded {
		t.Fatalf("assessment %+v", a)
	}
	if strings.Join(d.calls, " ") != string(agent.Judge)+":judge" {
		t.Errorf("a [review] panel replaced the class's judge: %v", d.calls)
	}
}

func TestAssessGateWithAnUnknownAgentFailsOpen(t *testing.T) {
	root := riskRoot(t, riskyAccept+"[assess]\nskill = \"assess-risk\"\nagent = \"stranger\"\n")
	_, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err == nil || !strings.Contains(err.Error(), filepath.Join(RequestsDir, "risky.toml")) || !strings.Contains(err.Error(), `agent "stranger" is not in the agents catalog`) {
		t.Errorf("open: %v", err)
	}
}
