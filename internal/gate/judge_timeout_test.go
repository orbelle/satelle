package gate

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/judgequota"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type blockingDispatcher struct {
	*fakeDispatcher
	block map[string]bool
}

func (b *blockingDispatcher) Dispatch(ctx context.Context, role agent.Role, req agent.Request) (agent.Result, error) {
	if !b.block[req.Binding.Name] {
		return b.fakeDispatcher.Dispatch(ctx, role, req)
	}
	b.mu.Lock()
	b.calls = append(b.calls, req.Binding.Name)
	b.mu.Unlock()
	<-ctx.Done()
	return agent.Result{Text: "partial output"}, ctx.Err()
}

func timeoutRun(gate workflow.Gate, fallbacks map[string]string, block ...string) (Run, *blockingDispatcher) {
	r, d := fallbackRun(gate, nil)
	r.Agents["slow"] = agent.Binding{Name: "slow", Command: "claude", Model: "model-slow"}
	r.Agents["slow2"] = agent.Binding{Name: "slow2", Command: "claude", Model: "model-slow2"}
	for from, to := range fallbacks {
		b := r.Agents[from]
		b.Fallback = to
		r.Agents[from] = b
	}
	bd := &blockingDispatcher{fakeDispatcher: d, block: map[string]bool{}}
	for _, n := range block {
		bd.block[n] = true
	}
	r.Dispatcher = bd
	return r, bd
}

func TestJudgeTimeoutIsErrorAndDoesNotFallBack(t *testing.T) {
	r, d := timeoutRun(workflow.Gate{Skill: "judge", Agent: "slow", Timeout: "50ms"}, map[string]string{"slow": "y1"}, "slow")
	book := judgequota.Book{Path: judgequota.Path(t.TempDir())}
	r.Quota = &book
	start := time.Now()
	rs, pass := r.Execute(context.Background())
	if time.Since(start) > 10*time.Second {
		t.Fatalf("the judge was not stopped at its bound: %v", time.Since(start))
	}
	if pass || len(rs) != 1 || rs[0].Result != Error {
		t.Fatalf("%v %+v", pass, rs)
	}
	if !strings.HasPrefix(rs[0].Notes, "timed out after 50ms (gates.g timeout)") || !strings.Contains(rs[0].Notes, "partial output") {
		t.Fatalf("notes %q", rs[0].Notes)
	}
	if !slices.Equal(d.calls, []string{"slow"}) || rs[0].FallbackFrom != nil {
		t.Fatalf("fallback asked: calls %v, %+v", d.calls, rs[0].FallbackFrom)
	}
	if _, skip := book.Until("slow"); skip {
		t.Fatal("a stopped judge was remembered as refused")
	}
	if rs[0].Change != nil {
		t.Fatalf("a stopped judge recorded a change: %+v", rs[0].Change)
	}
}

func TestQuotaSkippedFallbackTimeoutIsNotJudged(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	book := judgequota.Book{Path: judgequota.Path(t.TempDir()), Now: func() time.Time { return now }}
	if _, ok := book.Refused("dead", quotaRefusal); !ok {
		t.Fatal("quota refusal not recorded")
	}
	r, d := timeoutRun(workflow.Gate{Skill: "judge", Agent: "dead", Timeout: "50ms"}, map[string]string{"dead": "slow"}, "slow")
	r.Quota = &book
	rs, _ := r.Execute(context.Background())
	if rs[0].Result != Error || !slices.Equal(d.calls, []string{"slow"}) {
		t.Fatalf("calls %v %+v", d.calls, rs[0])
	}
	if !strings.Contains(rs[0].Notes, "fallback slow ran past its time limit and was stopped") || strings.Contains(rs[0].Notes, "fallback slow judged") {
		t.Fatalf("notes %q", rs[0].Notes)
	}
}

func TestPanelMemberTimeoutIsError(t *testing.T) {
	r, _ := timeoutRun(workflow.Gate{Skill: "judge", Panel: []string{"slow", "n1"}, Combine: workflow.CombineAll, Timeout: "50ms"}, nil, "slow")
	rs, pass := r.Execute(context.Background())
	if pass || rs[0].Result != Error {
		t.Fatalf("%v %+v", pass, rs[0])
	}
	if !strings.Contains(rs[0].Notes, "slow: error: timed out after 50ms (gates.g timeout)") {
		t.Fatalf("notes %q", rs[0].Notes)
	}
}

func TestInterruptedJudgeIsNotATimeout(t *testing.T) {
	r, d := timeoutRun(workflow.Gate{Skill: "judge", Agent: "slow", Timeout: "1m"}, map[string]string{"slow": "y1"}, "slow")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	rs, _ := r.Execute(ctx)
	if len(rs) == 1 && strings.Contains(rs[0].Notes, "timed out after") {
		t.Fatalf("an interrupted judge reads as a timeout: %q", rs[0].Notes)
	}
	if slices.Contains(d.calls, "y1") {
		t.Fatalf("an interrupted judge fell back: %v", d.calls)
	}
}

func TestJudgeBound(t *testing.T) {
	r := Run{CheckTimeout: time.Second}
	d, src, err := r.judgeBound("g", workflow.Gate{})
	if err != nil || d != 30*time.Minute || DefaultJudgeTimeout != 30*time.Minute || src != "default; set timeout on [gates.g] to raise it" {
		t.Fatalf("unset: %v %q %v", d, src, err)
	}
	d, src, err = r.judgeBound("g", workflow.Gate{Timeout: "5m"})
	if err != nil || d != 5*time.Minute || src != "gates.g timeout" {
		t.Fatalf("5m: %v %q %v", d, src, err)
	}
	_, _, err = r.judgeBound("g", workflow.Gate{Timeout: "x"})
	_, _, berr := r.bound("g", workflow.Gate{Timeout: "x"})
	if err == nil || berr == nil || err.Error() != berr.Error() {
		t.Fatalf("x: %v, bound %v", err, berr)
	}
}

type boundRecorder struct {
	*fakeDispatcher
	bound, readOnly [][]string
}

func (b *boundRecorder) Dispatch(ctx context.Context, role agent.Role, req agent.Request) (agent.Result, error) {
	b.bound = append(b.bound, req.ReadBound)
	b.readOnly = append(b.readOnly, req.ReadOnly)
	return b.fakeDispatcher.Dispatch(ctx, role, req)
}

func TestAskSetsReadBound(t *testing.T) {
	for name, c := range map[string]struct {
		worktree, scratch string
		want              []string
	}{
		"this repository": {want: []string{"/repo", "/record", "/repo/.satelle"}},
		"target":          {worktree: "/wt", scratch: "/scratch", want: []string{"/wt", "/record", "/scratch", "/repo/.satelle"}},
	} {
		t.Run(name, func(t *testing.T) {
			r, d := fallbackRun(workflow.Gate{Skill: "judge", Agent: "y1"}, nil)
			rec := &boundRecorder{fakeDispatcher: d}
			r.Dispatcher = rec
			r.Dir, r.RecordDir, r.Substrate, r.Worktree, r.Scratch = "/repo", "/record", "/repo/.satelle", c.worktree, c.scratch
			r.ReadOnly = []string{"/h/.local/share/mise", "/h/.config/mise"}
			r.Execute(context.Background())
			if len(rec.bound) != 1 || !slices.Equal(rec.bound[0], c.want) {
				t.Fatalf("read bound %q, want %q", rec.bound, c.want)
			}
			if len(rec.readOnly) != 1 || !slices.Equal(rec.readOnly[0], r.ReadOnly) {
				t.Fatalf("read-only %q, want %q", rec.readOnly, r.ReadOnly)
			}
		})
	}
}
