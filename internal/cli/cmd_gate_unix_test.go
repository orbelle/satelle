//go:build !windows

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

func fakeJudge(t *testing.T, verdict, notes string) string {
	t.Helper()
	bin, _ := fakeJudgeWithStdin(t, verdict, notes)
	return bin
}

func fakeJudgeWithStdin(t *testing.T, verdict, notes string) (string, string) {
	t.Helper()
	answer, _ := json.Marshal(map[string]string{"verdict": verdict, "notes": notes})
	result, _ := json.Marshal(map[string]any{"result": "judged\n" + string(answer), "usage": map[string]int{"input_tokens": 1, "output_tokens": 1}})
	bin := filepath.Join(t.TempDir(), "claude")
	stdinPath := bin + ".stdin"
	script := "#!/bin/sh\ncat > \"$0.stdin\"\nprintf '%s\\n' '" + string(result) + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, stdinPath
}

func writeDryWorkflow(t *testing.T, dir string) {
	t.Helper()
	agents, err := os.ReadFile(filepath.Join(dir, ".satelle", "agents.toml"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		".satelle/agents.toml": string(agents) + `
[agents.judge-yes]
command = "` + fakeJudge(t, "accept", "looks right\nsecond line of notes") + `"
model = "fake-yes"
tools = ["Read"]
[agents.judge-no]
command = "` + fakeJudge(t, "reject", "AC1: missing") + `"
model = "fake-no"
tools = ["Read"]
`,
		".satelle/workflows/dry.toml": `name = "dry"
[states.st-a]
start = true
[states.st-b]
terminal = true
[gates.ok]
skill = "dry-ok"
[gates.bad]
skill = "dry-bad"
[gates.one]
skill = "dry-review"
agent = "judge-yes"
diff_max_bytes = 1024
[gates.split]
skill = "dry-review"
panel = ["judge-yes", "judge-no"]
[[transition]]
from = ["st-a"]
to = "st-b"
groups = [{ mode = "parallel", gates = ["ok", "bad", "one", "split"] }]
`,
		".satelle/skills/dry-ok.md":     "---\ntype: check\n---\n```sh\necho first line\necho last line\n```\n",
		".satelle/skills/dry-bad.md":    "---\ntype: check\n---\n```sh\necho the check failed here\nexit 1\n```\n",
		".satelle/skills/dry-review.md": "---\nname: dry-review\n---\nReview it.\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	landIfPinned(t, dir)
}

func noGateRun(t *testing.T, id string) {
	t.Helper()
	if out := must(t, "ledger", "list", id); strings.Contains(out, "gate.run") {
		t.Fatalf("a dry run recorded a gate.run:\n%s", out)
	}
}

func TestGateRunPrintsTheResult(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeDryWorkflow(t, dir)
	id := createID(t, "story", "create", "--title", "dry")

	out := must(t, "gate", "run", "dry/ok", "--item", id, "--from", "st-a")
	for _, want := range []string{"gate ok  accept  (st-a -> st-b; dry run, nothing recorded)", "first line\nlast line"} {
		if !strings.Contains(out, want) {
			t.Fatalf("ok: no %q in\n%s", want, out)
		}
	}

	out, err := run(t, "", "gate", "run", "dry/bad", "--item", id, "--from", "st-a")
	if ExitCodeOf(err) != ExitBlocked || !strings.Contains(out, "gate bad  reject") || !strings.Contains(out, "the check failed here") {
		t.Fatalf("bad: exit %d\n%s", ExitCodeOf(err), out)
	}

	out = must(t, "gate", "run", "dry/one", "--item", id, "--from", "st-a")
	if !strings.Contains(out, "  judge judge-yes  fake-yes\n") || !strings.Contains(out, "looks right\nsecond line of notes") {
		t.Fatalf("one:\n%s", out)
	}
	if !strings.HasPrefix(out, "gate one  accept  (st-a -> st-b; dry run, nothing recorded)\n  judge judge-yes  fake-yes\n\n") {
		t.Fatalf("one: the judge line adds the model and nothing else changes:\n%s", out)
	}

	out, err = run(t, "", "gate", "run", "dry/split", "--item", id, "--from", "st-a")
	for _, want := range []string{"gate split  reject", "  judge-yes  fake-yes  accept", "  judge-no  fake-no  reject", "panel (all): 1 of 2 accept", "AC1: missing"} {
		if !strings.Contains(out, want) {
			t.Fatalf("split: no %q in\n%s", want, out)
		}
	}
	if ExitCodeOf(err) != ExitBlocked {
		t.Fatalf("split exit %d", ExitCodeOf(err))
	}
	noGateRun(t, id)
}

func TestGateRunShowInput(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeDryWorkflow(t, dir)
	id := createID(t, "story", "create", "--title", "dry")

	out := must(t, "gate", "run", "dry/bad", "--item", id, "--from", "st-a", "--show-input")
	for _, want := range []string{"gate bad  check", "SATELLE_ITEM=" + id, "SATELLE_FROM=st-a", `stdin: {"base":`, `"id":"` + id + `"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("check input: no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "the check failed here") {
		t.Fatalf("the check ran:\n%s", out)
	}
	if strings.Contains(out, "diff_max_bytes:") {
		t.Fatalf("check input printed diff_max_bytes:\n%s", out)
	}

	out = must(t, "gate", "run", "dry/one", "--item", id, "--from", "st-a", "--show-input")
	for _, want := range []string{"gate one  judge", "diff_max_bytes: 1024 (gates.one diff_max_bytes)", "judges: judge-yes"} {
		if !strings.Contains(out, want) {
			t.Fatalf("one judge input: no %q in\n%s", want, out)
		}
	}

	out = must(t, "gate", "run", "dry/split", "--item", id, "--from", "st-a", "--show-input")
	for _, want := range []string{"gate split  judge", "diff_max_bytes: 64000 (default; set diff_max_bytes on [gates.split] to change it)", "judges: judge-yes, judge-no", "prompt:\nJudge item " + id + " moving from"} {
		if !strings.Contains(out, want) {
			t.Fatalf("judge input: no %q in\n%s", want, out)
		}
	}
	noGateRun(t, id)
}

func TestGateRunRefusesAMalformedCall(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeDryWorkflow(t, dir)
	id := createID(t, "story", "create", "--title", "dry")
	if _, err := run(t, "", "gate", "run", "ok", "--item", id); err == nil || !strings.Contains(err.Error(), "<workflow>/<gate>") {
		t.Fatalf("no workflow: %v", err)
	}
	if _, err := run(t, "", "gate", "run", "dry/ok"); err == nil || !strings.Contains(err.Error(), "--item") {
		t.Fatalf("no item: %v", err)
	}
	if _, err := run(t, "", "gate", "run", "ghost/ok", "--item", id); err == nil || !strings.Contains(err.Error(), `no workflow "ghost"`) {
		t.Fatalf("unknown workflow: %v", err)
	}
}

func TestGateRunPartWorkflowGate(t *testing.T) {
	dir := partFixture(t)
	part := filepath.Join(dir, ".satelle", "repos", "x")
	writeFile(t, filepath.Join(part, "workflows", "infra.toml"), partInfraWorkflow+`[gates.format-vet]
skill = "part-ok"
[[transition]]
from = ["intake"]
to = "shipped"
groups = [{ mode = "sequential", gates = ["format-vet"] }]
`)
	writeFile(t, filepath.Join(part, "skills", "part-ok.md"), "---\ntype: check\n---\n```sh\necho part-gate-ran\n```\n")
	mapRepos(t, dir, "x")
	must(t, "validate")
	id := createID(t, "story", "create", "--title", "a", "--repo", "x", "--category", "c")
	if w := workflowOfItem(t, id); w != "x/infra" {
		t.Fatalf("workflow %q, want x/infra", w)
	}

	out := must(t, "gate", "run", "x/infra/format-vet", "--item", id)
	if !strings.Contains(out, "gate format-vet  accept") || !strings.Contains(out, "part-gate-ran") {
		t.Fatalf("part gate:\n%s", out)
	}
	out = must(t, "gate", "run", "x/infra/format-vet", "--item", id, "--show-input")
	if !strings.Contains(out, "gate format-vet  check") {
		t.Fatalf("part gate input:\n%s", out)
	}
	noGateRun(t, id)
}

func TestGateRunLedgerRecordsEffortAndPromptBytes(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	highBin, highStdin := fakeJudgeWithStdin(t, "accept", "single ok")
	medBin, medStdin := fakeJudgeWithStdin(t, "accept", "med ok")
	noneBin, noneStdin := fakeJudgeWithStdin(t, "accept", "none ok")
	agents, err := os.ReadFile(filepath.Join(dir, ".satelle", "agents.toml"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		".satelle/agents.toml": string(agents) + `
[agents.judge-high]
command = "` + highBin + `"
model = "fake-high"
effort = "high"
tools = ["Read"]
[agents.judge-med]
command = "` + medBin + `"
model = "fake-med"
effort = "medium"
tools = ["Read"]
[agents.judge-none]
command = "` + noneBin + `"
model = "fake-none"
tools = ["Read"]
`,
		".satelle/workflows/recorded.toml": `name = "recorded"
[states.st-a]
start = true
[states.st-b]
terminal = true
[gates.chk]
skill = "rec-ok"
[gates.single]
skill = "rec-review"
agent = "judge-high"
[gates.panel]
skill = "rec-review"
panel = ["judge-med", "judge-none"]
combine = "all"
[[transition]]
from = ["st-a"]
to = "st-b"
groups = [{ mode = "sequential", gates = ["chk", "single", "panel"] }]
`,
		".satelle/skills/rec-ok.md":     "---\ntype: check\n---\n```sh\necho ok\n```\n",
		".satelle/skills/rec-review.md": "---\nname: rec-review\n---\nReview it.\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	id := createID(t, "story", "create", "--workflow", "recorded", "--title", "record effort —é")
	must(t, "story", "set", id, "--status", "st-b")

	stdinBytes := func(path string) int {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read stdin capture %s: %v", path, err)
		}
		if len(b) == 0 {
			t.Fatalf("captured stdin %s is empty", path)
		}
		return len(b)
	}
	highBytes := stdinBytes(highStdin)
	medBytes := stdinBytes(medStdin)
	noneBytes := stdinBytes(noneStdin)

	out := must(t, "ledger", "list", id, "--kind", "gate.run", "--json")
	var events []struct {
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(out), &events); err != nil {
		t.Fatalf("unmarshal gate.run events: %v\n%s", err, out)
	}
	byGate := map[string]map[string]any{}
	for _, ev := range events {
		name, _ := ev.Payload["gate"].(string)
		byGate[name] = ev.Payload
	}
	if len(byGate) != 3 {
		t.Fatalf("expected 3 gate.run events, got %d:\n%s", len(byGate), out)
	}

	chk := byGate["chk"]
	for _, key := range []string{"effort", "prompt_bytes"} {
		if _, has := chk[key]; has {
			t.Errorf("check gate.run has %q: %v", key, chk)
		}
	}

	single := byGate["single"]
	if single["effort"] != "high" {
		t.Errorf("single gate.run effort = %v, want high", single["effort"])
	}
	if single["prompt_bytes"] != float64(highBytes) {
		t.Errorf("single gate.run prompt_bytes = %v, want %d", single["prompt_bytes"], highBytes)
	}

	panel := byGate["panel"]
	for _, key := range []string{"effort", "prompt_bytes"} {
		if _, has := panel[key]; has {
			t.Errorf("panel top-level gate.run has %q: %v", key, panel)
		}
	}
	members, ok := panel["members"].([]any)
	if !ok || len(members) != 2 {
		t.Fatalf("panel gate.run members = %v", panel["members"])
	}
	m0 := members[0].(map[string]any)
	if m0["binding"] != "judge-med" || m0["effort"] != "medium" || m0["prompt_bytes"] != float64(medBytes) {
		t.Errorf("panel member 0 = %v, want binding=judge-med effort=medium prompt_bytes=%d", m0, medBytes)
	}
	m1 := members[1].(map[string]any)
	if _, has := m1["effort"]; has {
		t.Errorf("panel member 1 without effort has effort key: %v", m1)
	}
	if m1["binding"] != "judge-none" || m1["prompt_bytes"] != float64(noneBytes) {
		t.Errorf("panel member 1 = %v, want binding=judge-none prompt_bytes=%d", m1, noneBytes)
	}
}

func TestGateRunJudgeBriefDeliveredOnStdin(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	agents, err := os.ReadFile(filepath.Join(dir, ".satelle", "agents.toml"))
	if err != nil {
		t.Fatal(err)
	}
	briefedBin, briefedCap := fakeJudgeWithStdin(t, "accept", "ok")
	plainBin, plainCap := fakeJudgeWithStdin(t, "accept", "ok")
	files := map[string]string{
		".satelle/agents.toml": string(agents) + `
[agents.judge-briefed]
command = "` + briefedBin + `"
model = "fake-briefed"
tools = ["Read"]
brief = "Read only the changed files and what they touch."
[agents.judge-plain]
command = "` + plainBin + `"
model = "fake-plain"
tools = ["Read"]
`,
		".satelle/workflows/brief.toml": `name = "brief"
[states.st-a]
start = true
[states.st-b]
terminal = true
[gates.briefed]
skill = "dry-review"
agent = "judge-briefed"
[gates.plain]
skill = "dry-review"
agent = "judge-plain"
[gates.mixed]
skill = "dry-review"
panel = ["judge-briefed", "judge-plain"]
[[transition]]
from = ["st-a"]
to = "st-b"
groups = [{ mode = "parallel", gates = ["briefed", "plain", "mixed"] }]
`,
		".satelle/skills/dry-review.md": "---\nname: dry-review\n---\nReview it.\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	id := createID(t, "story", "create", "--title", "brief check")

	must(t, "gate", "run", "brief/briefed", "--item", id, "--from", "st-a")
	briefedBytes, err := os.ReadFile(briefedCap)
	if err != nil {
		t.Fatal(err)
	}
	wantBriefed := "Judge item " + id + " moving from \"st-a\" to \"st-b\".\n\nBrief:\nRead only the changed files and what they touch.\n\nKind: story\n"
	if !strings.HasPrefix(string(briefedBytes), wantBriefed) {
		t.Fatalf("briefed stdin:\n%s\nwant prefix:\n%s", briefedBytes, wantBriefed)
	}

	must(t, "gate", "run", "brief/plain", "--item", id, "--from", "st-a")
	plainBytes, err := os.ReadFile(plainCap)
	if err != nil {
		t.Fatal(err)
	}
	wantPlain := "Judge item " + id + " moving from \"st-a\" to \"st-b\".\n\nKind: story\n"
	if strings.Contains(string(plainBytes), "Brief:") || !strings.HasPrefix(string(plainBytes), wantPlain) {
		t.Fatalf("plain stdin:\n%s\nwant prefix:\n%s", plainBytes, wantPlain)
	}

	out := must(t, "gate", "run", "brief/briefed", "--item", id, "--from", "st-a", "--show-input")
	if !strings.Contains(out, "prompt:\n"+wantBriefed) {
		t.Fatalf("briefed --show-input:\n%s", out)
	}

	out = must(t, "gate", "run", "brief/mixed", "--item", id, "--from", "st-a", "--show-input")
	for _, want := range []string{"prompt (judge-briefed):\n" + wantBriefed, "prompt (judge-plain):\n" + wantPlain} {
		if !strings.Contains(out, want) {
			t.Fatalf("mixed --show-input lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\nprompt:\n") {
		t.Fatalf("mixed --show-input printed a shared prompt header:\n%s", out)
	}
	noGateRun(t, id)
}

func TestGateRunFromWorktree(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeDryWorkflow(t, dir)
	sat := filepath.Join(dir, ".satelle")
	writeFile(t, filepath.Join(sat, reporeg.TrackedFile), "[repos.x]\norigin = \"https://github.com/o/x\"\n")
	writeFile(t, filepath.Join(sat, reporeg.LocalFile), "[repos.x]\npath = \""+checkoutWith(t, "https://github.com/o/x")+"\"\n")
	part := filepath.Join(sat, "repos", "x")
	writeFile(t, filepath.Join(part, "satelle.toml"), "[[workflows.rule]]\nworkflow = \"infra\"\ncategory = \"c\"\n")
	writeFile(t, filepath.Join(part, "workflows", "infra.toml"), "[states.intake]\nstart = true\n[states.shipped]\nterminal = true\n[gates.any]\nskill = \"part-ok\"\n[[transition]]\nfrom = [\"intake\"]\nto = \"shipped\"\ngroups = [{ gates = [\"any\"] }]\n")
	writeFile(t, filepath.Join(part, "skills", "part-ok.md"), "---\ntype: check\n---\n```sh\necho part-gate-ran\n```\n")
	pinFixture(t, dir)
	gittest.Git(t, dir, "checkout", "-q", "-b", "feat/x")
	id := createID(t, "story", "create", "--title", "dry")
	must(t, "story", "seat", id, "--session", "s-1", "--base", "origin/main")
	partID := createID(t, "story", "create", "--title", "part", "--repo", "x", "--workflow", "x/infra")

	writeFile(t, filepath.Join(sat, "skills", "dry-bad.md"), "---\ntype: check\n---\n```sh\necho the branch says fine\nexit 0\n```\n")
	gittest.Git(t, dir, "rm", "-q", ".satelle/repos/x/workflows/infra.toml")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "loosen")
	before := must(t, "ledger", "list", id)

	out, err := run(t, "", "gate", "run", "dry/bad", "--item", id, "--from", "st-a")
	if ExitCodeOf(err) != ExitBlocked || !strings.Contains(out, "the check failed here") || strings.Contains(out, "the branch says fine") {
		t.Fatalf("default: exit %d, want the snapshot copy's reject\n%s", ExitCodeOf(err), out)
	}
	out = must(t, "gate", "run", "dry/bad", "--item", id, "--from", "st-a", "--from-worktree")
	for _, want := range []string{"dry run of the work tree's .satelle, nothing recorded", "substrate: " + sat + " (work tree", "the branch says fine"} {
		if !strings.Contains(out, want) {
			t.Fatalf("--from-worktree: no %q in\n%s", want, out)
		}
	}

	out = must(t, "gate", "run", "x/infra/any", "--item", partID, "--from", "intake")
	if !strings.Contains(out, "part-gate-ran") {
		t.Fatalf("a part gate the branch deletes did not run from the snapshot:\n%s", out)
	}

	if after := must(t, "ledger", "list", id); after != before {
		t.Fatalf("a dry run wrote to the ledger:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	noGateRun(t, id)
	noGateRun(t, partID)
}
