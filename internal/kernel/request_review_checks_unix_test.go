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
)

func checksKernel(t *testing.T, class string, d agent.Dispatcher, skills ...string) (*Kernel, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, AgentsFile), reviewAgents)
	write(t, filepath.Join(root, "skills", "review-request.md"), "Review the request.\n")
	write(t, filepath.Join(root, "skills", "assess-risk.md"), "Assess the request's risk.\n")
	for i := 0; i+1 < len(skills); i += 2 {
		write(t, filepath.Join(root, "skills", skills[i]+".md"), skills[i+1])
	}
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

func checkSkill(script string) string {
	return "---\ntype: check\n---\n```sh\n" + script + "\n```\n"
}

func checksReview(checks ...string) string {
	q := make([]string, len(checks))
	for i, c := range checks {
		q[i] = `"` + c + `"`
	}
	return "[review]\nchecks = [" + strings.Join(q, ", ") + "]\n"
}

func checksAndJudge(checks ...string) string {
	return checksReview(checks...) + "skill = \"review-request\"\nagent = \"reviewer\"\n"
}

type checkStdin struct {
	ID      string `json:"id"`
	Request struct {
		ID        string         `json:"id"`
		Class     string         `json:"class"`
		Addressee item.Addressee `json:"addressee"`
		Body      string         `json:"body"`
	} `json:"request"`
}

func readStdin(t *testing.T, path string) checkStdin {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got checkStdin
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("stdin %q: %v", b, err)
	}
	return got
}

func TestReviewChecksFailingCheckRefusesOpenBeforeJudge(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := checksKernel(t, checksAndJudge("needs-res"), d, "needs-res", checkSkill("echo no resolution recorded; exit 1"))
	before := kindsOn(t, k, id)
	_, _, err := openGuarded(k, id, "Ship it?")
	if err == nil {
		t.Fatal("the open was not refused")
	}
	for _, want := range []string{"[review] check needs-res", "no resolution recorded", "refused the opening", "nothing was appended"} {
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
	if len(d.calls) != 0 {
		t.Errorf("the judge was dispatched: %v", d.calls)
	}
}

func TestReviewChecksPassingCheckThenJudgeDecides(t *testing.T) {
	for _, tc := range []struct {
		name, verdict string
		opens         bool
	}{{"accept", reviewAccept, true}, {"reject", reviewReject, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := &fakeDispatcher{answers: map[string]string{"reviewer": tc.verdict}}
			k, id := checksKernel(t, checksAndJudge("ok"), d, "ok", checkSkill("exit 0"))
			_, _, err := openGuarded(k, id, "Ship it?")
			if strings.Join(d.calls, " ") != reviewer("reviewer") {
				t.Errorf("dispatched %v", d.calls)
			}
			n := countKind(t, k, id, item.KindRequestOpened)
			if tc.opens {
				if err != nil || n != 1 {
					t.Errorf("open: %v, %d request.opened", err, n)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "refused the opening") || !strings.Contains(err.Error(), "bypass the pull request route") || n != 0 {
				t.Errorf("open: %v, %d request.opened", err, n)
			}
		})
	}
}

func TestReviewChecksRunInOrderAndStopAtFirstFailure(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := checksKernel(t, checksAndJudge("first", "second"), d,
		"first", checkSkill("touch first.ran; exit 0"),
		"second", checkSkill("echo second says no; exit 1"))
	_, _, err := openGuarded(k, id, "Ship it?")
	if err == nil || !strings.Contains(err.Error(), "check second") || !strings.Contains(err.Error(), "second says no") {
		t.Fatalf("open: %v", err)
	}
	if !exists(filepath.Join(k.Dir, "first.ran")) {
		t.Error("the first check did not run")
	}
	if len(d.calls) != 0 || countKind(t, k, id, item.KindRequestOpened) != 0 {
		t.Errorf("dispatched %v, %d request.opened", d.calls, countKind(t, k, id, item.KindRequestOpened))
	}
}

func TestReviewChecksRefuseTheAmend(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := checksKernel(t, checksAndJudge("gatekeep"), d, "gatekeep", checkSkill("test ! -f block || { echo amend blocked; exit 1; }"))
	r, _, err := openGuarded(k, id, "Ship it?")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(k.Dir, "block"), "")
	d.calls = nil
	_, err = k.AmendRequest(r.ID, "new body", "s-1", "me")
	if err == nil {
		t.Fatal("the amend was not refused")
	}
	for _, want := range []string{"check gatekeep", "amend blocked", "refused the amendment", "nothing was appended"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if n := countKind(t, k, id, item.KindRequestAmended); n != 0 {
		t.Errorf("%d request.amended appended", n)
	}
	if row, err := k.Request(r.ID); err != nil || row.Body != "Ship it?" {
		t.Errorf("row %+v, %v", row, err)
	}
	if len(d.calls) != 0 {
		t.Errorf("the judge was dispatched: %v", d.calls)
	}
}

func TestReviewChecksPassingAmendGetsTheRequestAndReachesTheJudge(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := checksKernel(t, checksAndJudge("record"), d, "record", checkSkill(`cat > "$SATELLE_ITEM.stdin"; exit 0`))
	r, _, err := openGuarded(k, id, "B-1")
	if err != nil {
		t.Fatal(err)
	}
	d.calls, d.reqs = nil, nil
	if _, err := k.AmendRequest(r.ID, "B-2", "s-1", "me"); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, k, id, item.KindRequestAmended); n != 1 {
		t.Errorf("%d request.amended", n)
	}
	got := readStdin(t, filepath.Join(k.Dir, id+".stdin"))
	if got.Request.ID != r.ID || got.Request.Body != "B-2" || got.Request.Class != "guarded" {
		t.Errorf("stdin %+v", got)
	}
	if strings.Join(d.calls, " ") != reviewer("reviewer") || !strings.Contains(d.reqs[0].Prompt, "B-2") {
		t.Errorf("dispatched %v", d.calls)
	}
}

func TestReviewChecksGetTheRequestOnStdin(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := checksKernel(t, checksAndJudge("record"), d, "record",
		checkSkill(`cat > "$SATELLE_ITEM.stdin"; printf %s "$SATELLE_ITEM" > item.env; exit 0`))
	if _, _, err := openGuarded(k, id, "B-123"); err != nil {
		t.Fatal(err)
	}
	got := readStdin(t, filepath.Join(k.Dir, id+".stdin"))
	want := item.IdentityAddressee([]string{"ada@example.com"})
	if got.ID != id || got.Request.Class != "guarded" || got.Request.Body != "B-123" || got.Request.ID != "" || got.Request.Addressee.String() != want.String() {
		t.Errorf("stdin %+v", got)
	}
	if b, err := os.ReadFile(filepath.Join(k.Dir, "item.env")); err != nil || string(b) != id {
		t.Errorf("SATELLE_ITEM %q, %v", b, err)
	}
}

func TestReviewChecksDoNotRunOnNote(t *testing.T) {
	for _, tc := range []struct {
		name, verdict string
		noted         bool
	}{{"accept", reviewAccept, true}, {"reject", reviewReject, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
			k, id := checksKernel(t, checksAndJudge("gatekeep"), d, "gatekeep",
				checkSkill(`if [ -f block ]; then touch "$SATELLE_ITEM.ran"; exit 1; fi; exit 0`))
			r, _, err := openGuarded(k, id, "Ship it?")
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(k.Dir, "block"), "")
			d.set("reviewer", tc.verdict)
			d.calls = nil
			_, err = k.NoteRequest(r.ID, "a note", "s-1", "me")
			if exists(filepath.Join(k.Dir, id+".ran")) {
				t.Error("the check ran on a note")
			}
			if strings.Join(d.calls, " ") != reviewer("reviewer") {
				t.Errorf("dispatched %v", d.calls)
			}
			n := countKind(t, k, id, item.KindRequestNoted)
			if tc.noted && (err != nil || n != 1) {
				t.Errorf("note: %v, %d request.noted", err, n)
			}
			if !tc.noted && (err == nil || !strings.Contains(err.Error(), "refused the note") || n != 0) {
				t.Errorf("note: %v, %d request.noted", err, n)
			}
		})
	}
}

func TestReviewChecksSkipPersonCommandsAndTransitionRequests(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{"reviewer": reviewAccept}}
	k, id := checksKernel(t, checksAndJudge("always-no"), d, "always-no", checkSkill(`touch "$SATELLE_ITEM.ran"; exit 1`))
	ran := filepath.Join(k.Dir, id+".ran")
	r, err := k.OpenRequest(id, "guarded", "person body", []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatalf("person open: %v", err)
	}
	if exists(ran) || strings.Join(d.calls, " ") != reviewer("reviewer") {
		t.Errorf("person open: check ran %v, dispatched %v", exists(ran), d.calls)
	}
	if _, err := k.AmendRequest(r.ID, "new", "", "me"); err != nil || exists(ran) {
		t.Errorf("person amend: %v, check ran %v", err, exists(ran))
	}
	it, err := k.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	tr, _, err := k.openAssessed(context.Background(), id, "guarded", "transition body", []string{"ada@example.com"}, "", "s-1", "me", &item.RequestTransition{From: it.Status, To: "done"})
	if err != nil || tr.Transition == nil || exists(ran) {
		t.Errorf("transition request: %+v, %v, check ran %v", tr.Transition, err, exists(ran))
	}
}

func TestReviewChecksWithoutJudge(t *testing.T) {
	d := &fakeDispatcher{answers: map[string]string{}}
	k, id := checksKernel(t, checksReview("ok"), d, "ok", checkSkill("exit 0"))
	r, _, err := openGuarded(k, id, "Ship it?")
	if err != nil || countKind(t, k, id, item.KindRequestOpened) != 1 || len(d.calls) != 0 {
		t.Fatalf("open: %v, dispatched %v", err, d.calls)
	}
	if _, err := k.NoteRequest(r.ID, "a note", "s-1", "me"); err != nil || countKind(t, k, id, item.KindRequestNoted) != 1 {
		t.Errorf("note: %v", err)
	}
	if _, err := k.AmendRequest(r.ID, "new", "s-1", "me"); err != nil || countKind(t, k, id, item.KindRequestAmended) != 1 {
		t.Errorf("amend: %v", err)
	}
	if len(d.calls) != 0 {
		t.Errorf("a judge was dispatched: %v", d.calls)
	}
	k.Dispatcher = nil
	if _, _, err := openGuarded(k, id, "Again?"); err != nil || countKind(t, k, id, item.KindRequestOpened) != 2 {
		t.Errorf("open with no dispatcher: %v", err)
	}
}
