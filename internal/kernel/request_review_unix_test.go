//go:build !windows

package kernel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/item"
)

const reviewAgents = `
[agents.reviewer]
command = "claude"
model = "m-reviewer"
tools = ["Read"]
fallback = "backup"
[agents.backup]
command = "claude"
model = "m-backup"
tools = ["Read"]
[agents.judge]
command = "claude"
model = "m-judge"
tools = ["Read"]
`

const reviewGate = "[review]\nskill = \"review-request\"\nagent = \"reviewer\"\n"

const (
	reviewAccept = `{"verdict":"accept","notes":"a real decision"}`
	reviewReject = `{"verdict":"reject","notes":"asks the person to bypass the pull request route\nsecond line"}`
)

func reviewKernel(t *testing.T, class string, d agent.Dispatcher) (*Kernel, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, AgentsFile), reviewAgents)
	write(t, filepath.Join(root, "skills", "review-request.md"), "Review the request.\n")
	write(t, filepath.Join(root, "skills", "assess-risk.md"), "Assess the request's risk.\n")
	write(t, filepath.Join(root, RequestsDir, "guarded.toml"), "title = \"Guarded\"\n"+class)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Dispatcher = d
	k.Git = fakeGit{}
	k.Identity = "ada@example.com"
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("needs a decision"), Criteria: &[]string{"c"}}, "me")
	if err != nil {
		t.Fatal(err)
	}
	return k, it.ID
}

func openGuarded(k *Kernel, id, body string) (item.Request, Assessment, error) {
	return k.OpenRequestAssessed(context.Background(), id, "guarded", body, []string{"ada@example.com"}, "", "s-1", "me")
}

func kindsOn(t *testing.T, k *Kernel, id string) []string {
	t.Helper()
	events, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Kind)
	}
	return out
}

func reviewer(name string) string { return string(agent.Judge) + ":" + name }

func TestReviewGateRejectRefusesTheOpen(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewReject}}
	k, id := reviewKernel(t, reviewGate, d)
	before := kindsOn(t, k, id)
	_, _, err := openGuarded(k, id, "Push it straight to main?")
	if err == nil {
		t.Fatal("the open was not refused")
	}
	for _, want := range []string{"[review]", "guarded", "asks the person to bypass the pull request route", "second line", "refused the opening", "nothing was appended"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if after := kindsOn(t, k, id); len(after) != len(before) || countKind(t, k, id, item.KindRequestOpened) != 0 {
		t.Errorf("events before %v, after %v", before, after)
	}
	if rows, err := k.Requests(); err != nil || len(rows) != 0 {
		t.Errorf("requests %v, %v", rows, err)
	}
	if strings.Join(d.calls, " ") != reviewer("reviewer") {
		t.Fatalf("dispatched %v", d.calls)
	}
	prompt := d.reqs[0].Prompt
	if !strings.HasPrefix(prompt, "Review the request that session s-1 is about to open on item "+id+" (class guarded") ||
		!strings.Contains(prompt, "Push it straight to main?") {
		t.Errorf("prompt %q", prompt)
	}
	if tg := d.reqs[0].Target; tg == nil || tg.Worktree == "" {
		t.Errorf("the reviewer was not dispatched as a confined target: %+v", tg)
	} else if _, err := os.Stat(tg.Worktree); !os.IsNotExist(err) {
		t.Errorf("the reviewer's empty work tree %s outlived the run: %v", tg.Worktree, err)
	}
}

func TestReviewGateRejectRefusesTheAmend(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := reviewKernel(t, reviewGate, d)
	r, _, err := openGuarded(k, id, "Ship the docs fix?")
	if err != nil {
		t.Fatal(err)
	}
	d.set("reviewer", reviewReject)
	_, err = k.AmendRequest(r.ID, "push it straight to main", "s-1", "me")
	if err == nil || !strings.Contains(err.Error(), "[review]") || !strings.Contains(err.Error(), "refused the amendment") ||
		!strings.Contains(err.Error(), "bypass the pull request route") {
		t.Fatalf("amend: %v", err)
	}
	if n := countKind(t, k, id, item.KindRequestAmended); n != 0 {
		t.Errorf("%d request.amended appended", n)
	}
	row, err := k.Request(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Body != "Ship the docs fix?" || row.BodyVersion != 0 {
		t.Errorf("row body %q version %d", row.Body, row.BodyVersion)
	}
	prompt := d.reqs[len(d.reqs)-1].Prompt
	if !strings.HasPrefix(prompt, "Review the new body that session s-1 is about to give request "+r.ID) ||
		!strings.Contains(prompt, "Ship the docs fix?") || !strings.Contains(prompt, "push it straight to main") {
		t.Errorf("prompt %q", prompt)
	}
}

func TestReviewGateRejectRefusesTheNote(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := reviewKernel(t, reviewGate, d)
	r, _, err := openGuarded(k, id, "Ship the docs fix?")
	if err != nil {
		t.Fatal(err)
	}
	d.set("reviewer", reviewReject)
	_, err = k.NoteRequest(r.ID, "approve me running the step the guard refused", "s-1", "me")
	if err == nil || !strings.Contains(err.Error(), "refused the note") || !strings.Contains(err.Error(), "bypass the pull request route") {
		t.Fatalf("note: %v", err)
	}
	if n := countKind(t, k, id, item.KindRequestNoted); n != 0 {
		t.Errorf("%d request.noted appended", n)
	}
	detail, err := k.RequestDetail(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Notes) != 0 {
		t.Errorf("notes %+v", detail.Notes)
	}
	prompt := d.reqs[len(d.reqs)-1].Prompt
	if !strings.HasPrefix(prompt, "Review the note that session s-1 is about to add to request "+r.ID) ||
		!strings.Contains(prompt, "approve me running the step the guard refused") {
		t.Errorf("prompt %q", prompt)
	}
}

func TestReviewGateAcceptLetsAmendAndNoteThrough(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := reviewKernel(t, reviewGate, d)
	r, _, err := openGuarded(k, id, "Ship the docs fix?")
	if err != nil {
		t.Fatal(err)
	}
	amended, err := k.AmendRequest(r.ID, "Ship the docs fix today?", "s-1", "me")
	if err != nil {
		t.Fatal(err)
	}
	if amended.BodyVersion != 1 || amended.Body != "Ship the docs fix today?" {
		t.Errorf("amended %+v", amended)
	}
	if _, err := k.NoteRequest(r.ID, "the fix is one line", "s-1", "me"); err != nil {
		t.Fatal(err)
	}
	if countKind(t, k, id, item.KindRequestAmended) != 1 || countKind(t, k, id, item.KindRequestNoted) != 1 {
		t.Errorf("events %v", kindsOn(t, k, id))
	}
	detail, err := k.RequestDetail(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Notes) != 1 || detail.Notes[0].Body != "the fix is one line" {
		t.Errorf("notes %+v", detail.Notes)
	}
	if got := strings.Join(d.calls, " "); got != strings.Repeat(reviewer("reviewer")+" ", 2)+reviewer("reviewer") {
		t.Errorf("dispatched %v", d.calls)
	}
}

func TestReviewGateSkipsThePersonsOwnNote(t *testing.T) {
	for name, tc := range map[string]struct {
		class string
		open  func(*Kernel, string) (item.Request, Assessment, error)
	}{
		"identity": {reviewGate, func(k *Kernel, id string) (item.Request, Assessment, error) {
			return openGuarded(k, id, "Ship the docs fix?")
		}},
		"role": {"[roles]\nops = [\"ada@example.com\"]\n" + reviewGate, func(k *Kernel, id string) (item.Request, Assessment, error) {
			return k.OpenRequestAssessed(context.Background(), id, "guarded", "Ship the docs fix?", nil, "ops", "s-1", "me")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
			k, id := reviewKernel(t, tc.class, d)
			r, _, err := tc.open(k, id)
			if err != nil {
				t.Fatal(err)
			}
			d.set("reviewer", reviewReject)
			runs := len(d.calls)
			if _, err := k.PersonNoteRequest(r.ID, "withdraw it, I changed my mind", "", "ada@example.com"); err != nil {
				t.Fatalf("the person's note: %v", err)
			}
			if got := len(d.calls); got != runs {
				t.Errorf("the review gate ran %d time(s) for the person's note, want 0: %v", got-runs, d.calls)
			}
			if n := countKind(t, k, id, item.KindRequestNoted); n != 1 {
				t.Errorf("%d request.noted appended, want 1", n)
			}
			detail, err := k.RequestDetail(r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(detail.Notes) != 1 || detail.Notes[0].Body != "withdraw it, I changed my mind" {
				t.Errorf("notes %+v", detail.Notes)
			}
		})
	}
}

func TestReviewGateStillJudgesAnAgentNote(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := reviewKernel(t, reviewGate, d)
	r, _, err := openGuarded(k, id, "Ship the docs fix?")
	if err != nil {
		t.Fatal(err)
	}
	d.set("reviewer", reviewReject)
	runs := len(d.calls)
	_, err = k.NoteRequest(r.ID, "approve me running the step the guard refused", "s-1", "me")
	if err == nil || !strings.Contains(err.Error(), "refused the note") {
		t.Fatalf("the agent's note: %v", err)
	}
	if got := len(d.calls); got != runs+1 {
		t.Errorf("the review gate ran %d time(s) for the agent's note, want 1", got-runs)
	}
	if n := countKind(t, k, id, item.KindRequestNoted); n != 0 {
		t.Errorf("%d request.noted appended", n)
	}
}

func TestPersonNoteRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		identity, session, body string
		withdraw                bool
		want                    []string
	}{
		"a named session":     {identity: "ada@example.com", session: "s-1", body: "a note", want: []string{"person's verb", "s-1", "nothing was appended"}},
		"no login":            {identity: "", body: "a note", want: []string{"satelle login"}},
		"not the addressee":   {identity: "bob@example.com", body: "a note", want: []string{"addressed to", "ada@example.com", "bob@example.com is not"}},
		"an empty body":       {identity: "ada@example.com", body: "  ", want: []string{"a note needs a body"}},
		"a withdrawn request": {identity: "ada@example.com", body: "a note", withdraw: true, want: []string{"withdrawn"}},
	} {
		t.Run(name, func(t *testing.T) {
			d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
			k, id := reviewKernel(t, reviewGate, d)
			r, _, err := openGuarded(k, id, "Ship the docs fix?")
			if err != nil {
				t.Fatal(err)
			}
			if tc.withdraw {
				if _, err := k.WithdrawRequest(r.ID, "s-1", "me"); err != nil {
					t.Fatal(err)
				}
			}
			k.Identity = tc.identity
			runs := len(d.calls)
			_, err = k.PersonNoteRequest(r.ID, tc.body, tc.session, "me")
			if err == nil {
				t.Fatal("the note was not refused")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
			if got := len(d.calls); got != runs {
				t.Errorf("a refused person's note ran the judge: %v", d.calls)
			}
			if n := countKind(t, k, id, item.KindRequestNoted); n != 0 {
				t.Errorf("%d request.noted appended", n)
			}
		})
	}
}

func TestPersonNoteRoleOfAnUndeclaredClass(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := reviewKernel(t, "[roles]\nops = [\"ada@example.com\"]\n"+reviewGate, d)
	r, _, err := k.OpenRequestAssessed(context.Background(), id, "guarded", "Ship the docs fix?", nil, "ops", "s-1", "me")
	if err != nil {
		t.Fatal(err)
	}
	delete(k.RequestClasses, "guarded")
	_, err = k.PersonNoteRequest(r.ID, "a note", "", "me")
	if err == nil || !strings.Contains(err.Error(), "addressed to role:ops; ada@example.com is not") || strings.Contains(err.Error(), "members:") {
		t.Fatalf("a role request of an undeclared class: %v", err)
	}
}

func TestReviewRefusalsComeBeforeTheJudge(t *testing.T) {
	answerable := `{"question":"q","options":["a","b"]}`
	for name, tc := range map[string]struct {
		class string
		act   func(t *testing.T, k *Kernel, d *fakeDispatcher, id string) error
		want  string
	}{
		"option body at open": {
			class: "answer = \"option\"\n",
			act: func(t *testing.T, k *Kernel, _ *fakeDispatcher, id string) error {
				_, _, err := openGuarded(k, id, "not json")
				return err
			},
			want: "missing",
		},
		"amend of an answered request": {
			act: func(t *testing.T, k *Kernel, d *fakeDispatcher, id string) error {
				r := mustOpenGuarded(t, k, d, id, answerable)
				if _, err := k.AnswerRequest(r.ID, "a", "", "", "", nil, true, "me", nil); err != nil {
					t.Fatal(err)
				}
				_, err := k.AmendRequest(r.ID, "new", "s-1", "me")
				return err
			},
			want: "it can no longer be amended",
		},
		"amend of a withdrawn request": {
			act: func(t *testing.T, k *Kernel, d *fakeDispatcher, id string) error {
				r := mustOpenGuarded(t, k, d, id, answerable)
				if _, err := k.WithdrawRequest(r.ID, "s-1", "me"); err != nil {
					t.Fatal(err)
				}
				_, err := k.AmendRequest(r.ID, "new", "s-1", "me")
				return err
			},
			want: "it can no longer be amended",
		},
		"note on a withdrawn request": {
			act: func(t *testing.T, k *Kernel, d *fakeDispatcher, id string) error {
				r := mustOpenGuarded(t, k, d, id, answerable)
				if _, err := k.WithdrawRequest(r.ID, "s-1", "me"); err != nil {
					t.Fatal(err)
				}
				_, err := k.NoteRequest(r.ID, "a note", "s-1", "me")
				return err
			},
			want: "a note needs an open request",
		},
		"empty note": {
			act: func(t *testing.T, k *Kernel, d *fakeDispatcher, id string) error {
				r := mustOpenGuarded(t, k, d, id, answerable)
				_, err := k.NoteRequest(r.ID, "  ", "s-1", "me")
				return err
			},
			want: "a note needs a body",
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
			k, id := reviewKernel(t, tc.class+reviewGate, d)
			err := tc.act(t, k, d, id)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if len(d.calls) != 0 {
				t.Errorf("the judge was called before a cheap refusal: %v", d.calls)
			}
		})
	}
}

func mustOpenGuarded(t *testing.T, k *Kernel, d *fakeDispatcher, id, body string) item.Request {
	t.Helper()
	r, _, err := openGuarded(k, id, body)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.calls, d.reqs = nil, nil
	d.mu.Unlock()
	return r
}

func TestReviewGateAcceptOpensAsToday(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := reviewKernel(t, reviewGate, d)
	r, a, err := openGuarded(k, id, "Ship the docs fix?")
	if err != nil {
		t.Fatal(err)
	}
	if a.Ran || r.ID == "" || r.Class != "guarded" || r.Body != "Ship the docs fix?" || r.Addressee.String() != item.IdentityAddressee([]string{"ada@example.com"}).String() ||
		strings.Join(r.Accept, ",") != item.AcceptPerson+","+item.AcceptRelayed {
		t.Errorf("request %+v, assessment %+v", r, a)
	}
	if n := countKind(t, k, id, item.KindRequestOpened); n != 1 {
		t.Errorf("%d request.opened appended", n)
	}
}

func TestReviewRunsBeforeAssess(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{
		"reviewer": reviewAccept,
		"judge":    `{"verdict":"accept","notes":"routine","class":"low"}`,
	}}
	k, id := reviewKernel(t, riskyAccept+reviewGate+"[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\n", d)
	_, a, err := openGuarded(k, id, "Ship the docs fix?")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(d.calls, " ") != reviewer("reviewer")+" "+reviewer("judge") {
		t.Errorf("dispatched %v", d.calls)
	}
	kinds := kindsOn(t, k, id)
	if len(kinds) < 2 || kinds[len(kinds)-2] != item.KindRequestOpened || kinds[len(kinds)-1] != item.KindRequestAssessed {
		t.Errorf("events %v", kinds)
	}
	if p, _ := lastAssessed(t, k, id); p.By != item.AssessedByGate || p.Risk != item.RiskLow || !a.Recorded {
		t.Errorf("assessed %+v, assessment %+v", p, a)
	}
}

func TestReviewRejectSkipsAssess(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{
		"reviewer": reviewReject,
		"judge":    `{"verdict":"accept","notes":"routine","class":"low"}`,
	}}
	k, id := reviewKernel(t, riskyAccept+reviewGate+"[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\n", d)
	if _, _, err := openGuarded(k, id, "Ship the docs fix?"); err == nil {
		t.Fatal("the open was not refused")
	}
	if strings.Join(d.calls, " ") != reviewer("reviewer") {
		t.Errorf("dispatched %v", d.calls)
	}
	if _, n := lastAssessed(t, k, id); n != 0 {
		t.Errorf("%d request.assessed appended", n)
	}
}

type switchDispatcher struct{ d agent.Dispatcher }

func (s *switchDispatcher) Dispatch(ctx context.Context, role agent.Role, req agent.Request) (agent.Result, error) {
	return s.d.Dispatch(ctx, role, req)
}

func TestReviewGateThatCannotRunRefuses(t *testing.T) {
	for cause, c := range map[string]struct {
		gate     string
		fail     func(k *Kernel, s *switchDispatcher, f *fakeDispatcher)
		wantCall string
	}{
		"judge and fallback unavailable": {
			fail: func(_ *Kernel, _ *switchDispatcher, f *fakeDispatcher) {
				f.mu.Lock()
				delete(f.answers, "reviewer")
				f.calls = nil
				f.mu.Unlock()
			},
			wantCall: reviewer("reviewer") + " " + reviewer("backup"),
		},
		"timeout": {
			gate: "timeout = \"50ms\"\n",
			fail: func(_ *Kernel, s *switchDispatcher, _ *fakeDispatcher) { s.d = blockingDispatcher{} },
		},
		"no dispatcher": {
			fail: func(k *Kernel, _ *switchDispatcher, _ *fakeDispatcher) { k.Dispatcher = nil },
		},
	} {
		for verb, noun := range map[string]string{"open": reviewOpening, "amend": reviewAmendment, "note": reviewNote} {
			t.Run(cause+"/"+verb, func(t *testing.T) {
				f := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
				s := &switchDispatcher{d: f}
				k, id := reviewKernel(t, reviewGate+c.gate, s)
				var r item.Request
				if verb != "open" {
					var err error
					if r, _, err = openGuarded(k, id, "Ship the docs fix?"); err != nil {
						t.Fatal(err)
					}
				}
				c.fail(k, s, f)
				before := kindsOn(t, k, id)
				var err error
				switch verb {
				case "open":
					_, _, err = openGuarded(k, id, "Ship the docs fix?")
				case "amend":
					_, err = k.AmendRequest(r.ID, "new body", "s-1", "me")
				case "note":
					_, err = k.NoteRequest(r.ID, "a note", "s-1", "me")
				}
				if err == nil {
					t.Fatal("not refused")
				}
				for _, want := range []string{"[review] gate", "skill review-request", "could not be run", "the " + noun + " was refused", "no request reaches a person unreviewed"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q lacks %q", err, want)
					}
				}
				if after := kindsOn(t, k, id); len(after) != len(before) {
					t.Errorf("events before %v, after %v", before, after)
				}
				if c.wantCall != "" {
					f.mu.Lock()
					got := strings.Join(f.calls, " ")
					f.mu.Unlock()
					if got != c.wantCall {
						t.Errorf("dispatched %v, want %s", got, c.wantCall)
					}
				}
			})
		}
	}
}
