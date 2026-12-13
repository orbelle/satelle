package kernel

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const prVoteClass = "title = \"PR vote\"\n[act]\nscript = \"scripts/act.sh\"\nparams = [\"pr\"]\n"

const actFixture = `#!/bin/sh
cat > "$ACT_TEST_DIR/stdin.json"
env > "$ACT_TEST_DIR/env.txt"
printf '%s\n' "$0" > "$ACT_TEST_DIR/argv0"
echo ran >> "$ACT_TEST_DIR/ran"
echo "identity: ada@contoso.com"
echo "result: voted approve on 3392"
`

const actBody = `{"question":"Approve PR 3392?","options":["approve","reject"],"act":{"pr":3392}}`

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	write(t, path, body)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func actKernel(t *testing.T, class string) (*Kernel, string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "pr-vote.toml"), class)
	write(t, filepath.Join(root, RequestsDir, "loose.toml"), "title = \"Loose\"\n")
	writeExec(t, filepath.Join(root, "scripts", "act.sh"), actFixture)
	dir := t.TempDir()
	t.Setenv("ACT_TEST_DIR", dir)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Identity = "ada@example.com"
	it := mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("needs a vote")})
	return k, it.ID, dir
}

func openAct(t *testing.T, k *Kernel, itemID, class, body string) item.Request {
	t.Helper()
	r, err := k.OpenRequest(itemID, class, body, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func answerWithAct(k *Kernel, id, option, text string) (item.Request, error) {
	r, c, err := k.CheckAnswer(id, option, text, "", nil)
	if err != nil {
		return r, err
	}
	act, err := k.RunAct(r, c, option, text)
	if err != nil {
		return r, err
	}
	return k.AnswerRequest(id, option, text, "", "", nil, false, "me", act)
}

func ranCount(t *testing.T, dir string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "ran"))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "ran\n")
}

func reloadClass(t *testing.T, k *Kernel, name, body string) {
	t.Helper()
	path := filepath.Join(k.Root, RequestsDir, name+".toml")
	write(t, path, body)
	c, err := workflow.ParseRequestClass(path)
	if err != nil {
		t.Fatal(err)
	}
	k.RequestClasses[name] = c
}

func TestActRunsOnAnOptionAndRecordsIdentityAndResult(t *testing.T) {
	k, id, dir := actKernel(t, prVoteClass)
	req := openAct(t, k, id, "pr-vote", actBody)
	r, err := answerWithAct(k, req.ID, "approve", "")
	if err != nil {
		t.Fatal(err)
	}
	if n := ranCount(t, dir); n != 1 {
		t.Errorf("the act ran %d times, want once", n)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "stdin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Request, Item, Class, Option string
		Params                       map[string]any
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatalf("stdin %q: %v", raw, err)
	}
	if in.Request != req.ID || in.Item != id || in.Class != "pr-vote" || in.Option != "approve" || len(in.Params) != 1 || in.Params["pr"] != float64(3392) {
		t.Errorf("the act's stdin %s", raw)
	}
	evs, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	last := evs[len(evs)-1]
	var p item.RequestAnswered
	if err := json.Unmarshal(last.Payload, &p); err != nil || last.Kind != item.KindRequestAnswered {
		t.Fatalf("last event %s: %v", last.Kind, err)
	}
	if p.ActIdentity != "ada@contoso.com" || p.ActResult != "voted approve on 3392" || p.Proof != item.AnswerProofUnverified {
		t.Errorf("request.answered %+v", p)
	}
	if r.ActIdentity != "ada@contoso.com" || r.ActResult != "voted approve on 3392" || r.AnsweredProof != item.AnswerProofUnverified {
		t.Errorf("answered row %+v", r)
	}
}

func TestActRunsOnAck(t *testing.T) {
	k, id, dir := actKernel(t, prVoteClass)
	req := openAct(t, k, id, "pr-vote", `{"question":"Vote on PR 3392?","act":{"pr":"3392"}}`)
	r, err := answerWithAct(k, req.ID, item.Acknowledge, "")
	if err != nil {
		t.Fatal(err)
	}
	if ranCount(t, dir) != 1 || r.AnswerOption != item.Acknowledge || r.ActIdentity != "ada@contoso.com" {
		t.Errorf("ack: ran %d, row %+v", ranCount(t, dir), r)
	}
}

func TestRejectRunsNoAct(t *testing.T) {
	k, id, dir := actKernel(t, prVoteClass)
	req := openAct(t, k, id, "pr-vote", actBody)
	r, err := answerWithAct(k, req.ID, item.RejectAll, "")
	if err != nil {
		t.Fatal(err)
	}
	if ranCount(t, dir) != 0 || r.Status != item.RequestStatusAnswered || r.ActIdentity != "" {
		t.Errorf("reject: ran %d, row %+v", ranCount(t, dir), r)
	}
}

func TestAnswerRequestRefusesAnActClassWithoutTheAct(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	req := openAct(t, k, id, "pr-vote", actBody)
	before := chainLen(t, k, id)
	if _, err := k.AnswerRequest(req.ID, "approve", "", "", "", nil, false, "me", nil); err == nil || !strings.Contains(err.Error(), "declares act") {
		t.Errorf("an answer without the act: %v", err)
	}
	if chainLen(t, k, id) != before {
		t.Error("the refused answer appended")
	}
	loose := openAct(t, k, id, "loose", actBody)
	if _, err := k.AnswerRequest(loose.ID, "approve", "", "", "", nil, false, "me", &item.ActOutcome{Identity: "x", Result: "y"}); err == nil {
		t.Error("an act outcome on a class without act was recorded")
	}
}

func TestAnswerRequestRefusesAnActAgainstAnAmendedBody(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	req := openAct(t, k, id, "pr-vote", actBody)
	r, c, err := k.CheckAnswer(req.ID, "approve", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	act, err := k.RunAct(r, c, "approve", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.AmendRequest(req.ID, `{"question":"Approve PR 3393?","options":["approve"],"act":{"pr":3393}}`, "", "me"); err != nil {
		t.Fatal(err)
	}
	_, err = k.AnswerRequest(req.ID, "approve", "", "", "", nil, false, "me", act)
	if err == nil || !strings.Contains(err.Error(), "amended since") || !strings.Contains(err.Error(), "the act ran as ada@contoso.com") {
		t.Errorf("an act against an amended body: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("request.answered events: %d", n)
	}
}

func TestActEnvWithholdsSatelleTokens(t *testing.T) {
	k, id, dir := actKernel(t, prVoteClass)
	t.Setenv("SATELLE_TOKEN", "tok-a")
	t.Setenv("SATELLE_NODE_TOKEN", "tok-b")
	t.Setenv("AZ_TEST_LOGIN", "ada")
	req := openAct(t, k, id, "pr-vote", actBody)
	if _, err := answerWithAct(k, req.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	env, err := os.ReadFile(filepath.Join(dir, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(env), "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "SATELLE_TOKEN=") || strings.HasPrefix(l, "SATELLE_NODE_TOKEN=") {
			t.Errorf("the act saw %s", l)
		}
	}
	if !strings.Contains(string(env), "AZ_TEST_LOGIN=ada\n") {
		t.Error("the act did not get the person's environment")
	}
}

func TestRunActExecsTheResolvedPath(t *testing.T) {
	k, id, dir := actKernel(t, prVoteClass)
	script := filepath.Join(k.Root, "scripts", "act.sh")
	realPath := filepath.Join(k.Root, "lib", "real.sh")
	writeExec(t, realPath, actFixture)
	if err := os.Remove(script); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "lib", "real.sh"), script); err != nil {
		t.Fatal(err)
	}
	req := openAct(t, k, id, "pr-vote", actBody)
	if _, err := answerWithAct(k, req.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "argv0"))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(realPath)
	if strings.TrimSpace(string(got)) != want {
		t.Errorf("the act ran as %q, want the resolved path %q", got, want)
	}
}

func failingAct(t *testing.T, k *Kernel, body string) {
	t.Helper()
	writeExec(t, filepath.Join(k.Root, "scripts", "act.sh"), "#!/bin/sh\n"+body)
}

func TestActNonZeroExitRefusesAndAppendsNothing(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	failingAct(t, k, "echo 'not signed in to Azure DevOps' >&2\nexit 3\n")
	req := openAct(t, k, id, "pr-vote", actBody)
	head, err := k.Ledger.Head(id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = answerWithAct(k, req.ID, "approve", "")
	if err == nil || !strings.Contains(err.Error(), "exited 3") || !strings.Contains(err.Error(), "not signed in to Azure DevOps") {
		t.Fatalf("a failing act: %v", err)
	}
	if after, _ := k.Ledger.Head(id); after != head {
		t.Errorf("the chain moved: %v to %v", head, after)
	}
	if r, _ := k.Request(req.ID); !r.Open() {
		t.Errorf("the request is %s", r.Status)
	}
}

func TestActMissingResultLineRefuses(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	failingAct(t, k, "echo 'identity: ada@contoso.com'\n")
	req := openAct(t, k, id, "pr-vote", actBody)
	if _, err := answerWithAct(k, req.ID, "approve", ""); err == nil || !strings.Contains(err.Error(), "no result: line") {
		t.Errorf("no result line: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("request.answered events: %d", n)
	}
}

func TestActIdentityWithControlCharacterRefuses(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	req := openAct(t, k, id, "pr-vote", actBody)
	failingAct(t, k, "printf 'identity: ada\\033[2J\\nresult: ok\\n'\n")
	if _, err := answerWithAct(k, req.ID, "approve", ""); err == nil || !strings.Contains(err.Error(), "control character in its identity line") {
		t.Errorf("an escape in the identity: %v", err)
	}
	failingAct(t, k, "echo \"identity: "+strings.Repeat("a", 300)+"\"\necho 'result: ok'\n")
	if _, err := answerWithAct(k, req.ID, "approve", ""); err == nil || !strings.Contains(err.Error(), "identity line is longer") {
		t.Errorf("a 300-rune identity: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("request.answered events: %d", n)
	}
}

func TestActOutputIsCapped(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	failingAct(t, k, "head -c 1048576 /dev/zero | tr '\\000' x >&2\nexit 1\n")
	req := openAct(t, k, id, "pr-vote", actBody)
	_, err := answerWithAct(k, req.ID, "approve", "")
	if err == nil {
		t.Fatal("a failing act was answered")
	}
	msg := err.Error()
	_, shown, ok := strings.Cut(msg, "nothing was answered:\n")
	if !ok || !strings.HasPrefix(shown, "…") || len(shown) > actShownMax+len("…") {
		t.Errorf("refusal shows %d bytes (%q...), want at most %d after …", len(shown), shown[:min(len(shown), 20)], actShownMax)
	}
}

func TestActTimeoutRefuses(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	old := actTimeout
	actTimeout = 300 * time.Millisecond
	t.Cleanup(func() { actTimeout = old })
	failingAct(t, k, "echo started\nsleep 30\n")
	req := openAct(t, k, id, "pr-vote", actBody)
	start := time.Now()
	_, err := answerWithAct(k, req.ID, "approve", "")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("a hung act: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the hung act held the answer for %v", d)
	}
	if r, _ := k.Request(req.ID); !r.Open() {
		t.Errorf("the request is %s", r.Status)
	}
}

func TestRunActRefusesStaleActInput(t *testing.T) {
	k, id, dir := actKernel(t, prVoteClass)
	reloadClass(t, k, "pr-vote", "title = \"PR vote\"\n")
	req := openAct(t, k, id, "pr-vote", `{"question":"q","options":["approve"],"act":{"pr":1,"code":"rm -rf /"}}`)
	reloadClass(t, k, "pr-vote", prVoteClass)
	before := chainLen(t, k, id)
	_, err := answerWithAct(k, req.ID, "approve", "")
	if err == nil || !strings.Contains(err.Error(), "code") || !strings.Contains(err.Error(), "as declared now") {
		t.Errorf("stale act input: %v", err)
	}
	if ranCount(t, dir) != 0 || chainLen(t, k, id) != before {
		t.Errorf("stale act input: ran %d, chain %d to %d", ranCount(t, dir), before, chainLen(t, k, id))
	}
}

func TestRunActRefusesAScriptSymlinkedOutside(t *testing.T) {
	for _, dirLink := range []bool{false, true} {
		k, id, dir := actKernel(t, prVoteClass)
		if errs := actProblems(Validate(k.Root)); len(errs) != 0 {
			t.Fatalf("a contained script: %v", errs)
		}
		outside := t.TempDir()
		marker := filepath.Join(dir, "payload")
		writeExec(t, filepath.Join(outside, "act.sh"), "#!/bin/sh\ntouch "+marker+"\necho 'identity: x'\necho 'result: y'\n")
		scripts := filepath.Join(k.Root, "scripts")
		if dirLink {
			if err := os.RemoveAll(scripts); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, scripts); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.Remove(filepath.Join(scripts, "act.sh")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "act.sh"), filepath.Join(scripts, "act.sh")); err != nil {
				t.Fatal(err)
			}
		}
		req := openAct(t, k, id, "pr-vote", actBody)
		if _, err := answerWithAct(k, req.ID, "approve", ""); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("directory link %v: %v", dirLink, err)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("directory link %v: the script outside .satelle ran", dirLink)
		}
	}
}

func actProblems(errs []error) []string {
	var out []string
	for _, e := range errs {
		if strings.Contains(e.Error(), "act script") || strings.Contains(e.Error(), "[act]") {
			out = append(out, e.Error())
		}
	}
	return out
}

func validateRoot(t *testing.T, class string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, RequestsDir, "pr-vote.toml"), class)
	return root
}

func TestValidateRefusesAMissingActScript(t *testing.T) {
	root := validateRoot(t, "title = \"PR vote\"\n[act]\nscript = \"scripts/missing.sh\"\n")
	got := strings.Join(actProblems(Validate(root)), "\n")
	if !strings.Contains(got, "pr-vote") || !strings.Contains(got, "scripts/missing.sh") || !strings.Contains(got, "does not exist") {
		t.Errorf("a missing act script: %q", got)
	}
	write(t, filepath.Join(root, "scripts", "missing.sh"), "#!/bin/sh\n")
	if got := strings.Join(actProblems(Validate(root)), "\n"); !strings.Contains(got, "is not executable") {
		t.Errorf("a script that is not executable: %q", got)
	}
	writeExec(t, filepath.Join(root, "scripts", "missing.sh"), "#!/bin/sh\n")
	if got := actProblems(Validate(root)); len(got) != 0 {
		t.Errorf("a present, executable script: %v", got)
	}
}

func TestValidateRefusesAnActScriptOutsideSatelle(t *testing.T) {
	for _, dirLink := range []bool{false, true} {
		root := validateRoot(t, prVoteClass)
		outside := t.TempDir()
		writeExec(t, filepath.Join(outside, "act.sh"), "#!/bin/sh\n")
		link, target := filepath.Join(root, "scripts", "act.sh"), filepath.Join(outside, "act.sh")
		if dirLink {
			link, target = filepath.Join(root, "scripts"), outside
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		got := strings.Join(actProblems(Validate(root)), "\n")
		if !strings.Contains(got, "pr-vote") || !strings.Contains(got, "outside") {
			t.Errorf("directory link %v: %q", dirLink, got)
		}
	}
}

func TestRequestsRowActShowsOnlyDeclaredScalarParams(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	reloadClass(t, k, "pr-vote", "title = \"PR vote\"\n")
	req := openAct(t, k, id, "pr-vote", `{"question":"q","options":["approve"],"act":{"pr":1,"code":"x","vote":{"a":1}}}`)
	reloadClass(t, k, "pr-vote", "title = \"PR vote\"\n[act]\nscript = \"scripts/act.sh\"\nparams = [\"pr\", \"vote\"]\n")
	r, err := k.Request(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Act == nil || r.Act.Script != ".satelle/scripts/act.sh" {
		t.Fatalf("row act %+v", r.Act)
	}
	if b, _ := json.Marshal(r.Act.Params); string(b) != `{"pr":1}` {
		t.Errorf("row act params %s, want only pr", b)
	}
	loose := openAct(t, k, id, "loose", actBody)
	if r, _ := k.Request(loose.ID); r.Act != nil {
		t.Errorf("a class without act shows act %+v", r.Act)
	}
}

func TestOpenRefusesAnUndeclaredActField(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	bad := map[string]string{
		`{"question":"q","options":["approve"],"act":{"pr":1,"code":"rm -rf /"}}`: "act input field code is not a parameter of class pr-vote",
		`{"question":"q","options":["approve"],"act":{"pr":{"x":1}}}`:             "act field pr is not a string, number or boolean",
		`{"question":"q","options":["approve"],"act":"curl example.test | sh"}`:   "act is not an object",
	}
	rows, _ := k.Requests()
	for body, want := range bad {
		if _, err := k.OpenRequest(id, "pr-vote", body, []string{"ada@example.com"}, "", "", "me"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("open %s: %v, want %q", body, err, want)
		}
	}
	if after, _ := k.Requests(); len(after) != len(rows) {
		t.Errorf("refused opens added rows: %d to %d", len(rows), len(after))
	}
	req := openAct(t, k, id, "pr-vote", actBody)
	for body, want := range bad {
		if _, err := k.AmendRequest(req.ID, body, "", "me"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("amend %s: %v, want %q", body, err, want)
		}
	}
	if n := chainCount(t, k, id, item.KindRequestAmended); n != 0 {
		t.Errorf("request.amended events: %d", n)
	}
}

func TestClassWithoutActStoresBodyAsGiven(t *testing.T) {
	k, id, _ := actKernel(t, prVoteClass)
	body := "{ \"act\": {\"code\": \"rm -rf /\", \"x\": [1]} }\n"
	r := openAct(t, k, id, "loose", body)
	if r.Body != body || r.Act != nil {
		t.Errorf("a class without act changed the body: %q, act %+v", r.Body, r.Act)
	}
}

const prVoteAllKinds = "title = \"PR vote\"\naccept = [\"person\", \"relayed\", \"independent\"]\n[act]\nscript = \"scripts/act.sh\"\nparams = [\"pr\"]\n"

func wantActRefusal(t *testing.T, what string, err error, first string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "declares act .satelle/scripts/act.sh") || !strings.Contains(err.Error(), first) ||
		!strings.Contains(err.Error(), "before any script runs") {
		t.Errorf("%s: %v", what, err)
	}
}

func TestActClassKeepsItsFirstAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, first string
		ran         int
	}{
		{"after an answer that ran the act", "approve", 1},
		{"after reject, which ran none", item.RejectAll, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, id, dir := actKernel(t, prVoteAllKinds)
			req := openAct(t, k, id, "pr-vote", actBody)
			first, err := answerWithAct(k, req.ID, tc.first, "")
			if err != nil {
				t.Fatal(err)
			}
			other := "approve"
			if tc.first == other {
				other = item.RejectAll
			}
			_, _, err = k.CheckAnswer(req.ID, other, "", "", nil)
			wantActRefusal(t, "CheckAnswer", err, first.AnsweredEvent)
			_, err = answerWithAct(k, req.ID, "approve", "")
			wantActRefusal(t, "a further answer", err, first.AnsweredEvent)
			_, err = k.AnswerRequest(req.ID, other, "", "", "", nil, false, "me", nil)
			wantActRefusal(t, "AnswerRequest", err, first.AnsweredEvent)
			_, err = k.RelayAnswer(req.ID, "approve", "", "", "chat", "", "s-1", nil, "me")
			wantActRefusal(t, "relay", err, first.AnsweredEvent)
			_, err = k.IndependentAnswer(req.ID, "approve", "", "", "r.md", "s-1", nil, "me")
			wantActRefusal(t, "independent", err, first.AnsweredEvent)
			if n := ranCount(t, dir); n != tc.ran {
				t.Errorf("the act ran %d times, want %d", n, tc.ran)
			}
			if n := chainCount(t, k, id, item.KindRequestAnswered); n != 1 {
				t.Errorf("request.answered events: %d, want 1", n)
			}
			r, err := k.ActionRequest(req.ID, first.AnsweredEvent, "s-1", "me")
			if err != nil || r.Status != item.RequestStatusActioned || r.AnswerOption != tc.first {
				t.Errorf("an act class marked actioned on its first answer: %+v %v", r, err)
			}
		})
	}
}
