//go:build linux

package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/judgequota"
)

const (
	missingAgent = "claude"
	missingTwo   = "grok"
)

func fakeAgent(t *testing.T, body string) string {
	t.Helper()
	return fakeNamed(t, "claude", body)
}

func fakeGrok(t *testing.T, body string) string {
	t.Helper()
	return fakeNamed(t, "grok", body)
}

func fakeNamed(t *testing.T, name, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), name)
	writeExec(t, bin, "#!/bin/sh\n"+body)
	return bin
}

func answeringAgent(t *testing.T) string {
	t.Helper()
	return fakeAgent(t, "cat > \"$0.stdin\"\necho x >> \"$0.count\"\necho '{\"result\":\"ok\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}'\n")
}

func writeProbeWorkflow(t *testing.T, dir, coder, judge string) {
	t.Helper()
	t.Setenv("PATH", shadowAgentPath(t, os.Getenv("PATH"), missingAgent, missingTwo))
	agents := filepath.Join(dir, ".satelle", "agents.toml")
	shipped, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, agents, string(shipped)+"\n[agents.probe-coder]\ncommand = \""+coder+"\"\ntools = [\"Read\", \"Edit\", \"Write\", \"Bash\"]\n\n[agents.probe-judge]\ncommand = \""+judge+"\"\ntools = [\"Read\", \"Grep\", \"Glob\"]\n")
	writeFile(t, filepath.Join(dir, ".satelle", "workflows", "probe.toml"), `name = "probe"
[states.open]
start = true
[states.work]
performer = { agent = "probe-coder", skill = "probe-work" }
[states.done]
terminal = true
[gates.review]
skill = "probe-review"
agent = "probe-judge"
[gates.again]
skill = "probe-review"
agent = "probe-judge"
[[transition]]
from = ["open"]
to = "work"
[[transition]]
from = ["work"]
to = "done"
groups = [{ mode = "parallel", gates = ["review", "again"] }]
`)
	writeFile(t, filepath.Join(dir, ".satelle", "skills", "probe-work.md"), "---\nname: probe-work\n---\nDo the work.\n")
	writeFile(t, filepath.Join(dir, ".satelle", "skills", "probe-review.md"), "---\nname: probe-review\n---\nReview it.\n")
	commitAll(t, dir, "probe workflow")
}

func shadowAgentPath(t *testing.T, path string, hidden ...string) string {
	t.Helper()
	var out []string
	for _, dir := range filepath.SplitList(path) {
		holds := slices.ContainsFunc(hidden, func(name string) bool {
			_, err := os.Stat(filepath.Join(dir, name))
			return err == nil
		})
		if !holds {
			out = append(out, dir)
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Logf("dropping %s from PATH: %v", dir, err)
			continue
		}
		shadow := t.TempDir()
		for _, e := range entries {
			if slices.Contains(hidden, e.Name()) {
				continue
			}
			if err := os.Symlink(filepath.Join(dir, e.Name()), filepath.Join(shadow, e.Name())); err != nil {
				t.Fatal(err)
			}
		}
		out = append(out, shadow)
	}
	return strings.Join(out, string(os.PathListSeparator))
}

func TestShadowAgentPathLeavesAgentFreeDirectoriesAlone(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeExec(t, filepath.Join(a, "git"), "#!/bin/sh\nexit 0\n")
	writeExec(t, filepath.Join(b, missingAgent), "#!/bin/sh\nexit 0\n")
	writeExec(t, filepath.Join(b, "sibling"), "#!/bin/sh\nexit 0\n")
	sep := string(os.PathListSeparator)
	got := filepath.SplitList(shadowAgentPath(t, a+sep+b, missingAgent, missingTwo))
	if len(got) != 2 || got[0] != a || got[1] == b {
		t.Fatalf("path %q, want %s kept and %s shadowed", got, a, b)
	}
	if _, err := os.Lstat(filepath.Join(got[1], missingAgent)); !os.IsNotExist(err) {
		t.Errorf("the shadow of %s holds %s: %v", b, missingAgent, err)
	}
	if _, err := os.Stat(filepath.Join(got[1], "sibling")); err != nil {
		t.Errorf("the shadow of %s lost its sibling tool: %v", b, err)
	}
	if p := shadowAgentPath(t, a, missingAgent, missingTwo); p != a {
		t.Errorf("a path with no agent directory came back as %q, want %q", p, a)
	}
}

func TestWriteProbeWorkflowKeepsADirectoryThatHoldsAnAgentBesideGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	f := newDoctorFixture(t)
	sys := t.TempDir()
	if err := os.Symlink(git, filepath.Join(sys, "git")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{missingAgent, missingTwo, "satelle-sibling-tool"} {
		writeExec(t, filepath.Join(sys, name), "#!/bin/sh\nexit 0\n")
	}
	t.Setenv("PATH", sys+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeProbeWorkflow(t, f.dir, answeringAgent(t), missingAgent)
	if _, err := exec.LookPath("satelle-sibling-tool"); err != nil {
		t.Errorf("a tool beside the agent CLI dropped off PATH: %v", err)
	}
	first := filepath.SplitList(os.Getenv("PATH"))[0]
	if p, err := exec.LookPath("git"); err != nil || filepath.Dir(p) != first {
		t.Errorf("git resolves to %q (%v), want it in %s, the shadow of the directory that holds it", p, err, first)
	}
	for _, name := range []string{missingAgent, missingTwo} {
		if p, err := exec.LookPath(name); err == nil {
			t.Errorf("%s still resolves to %s", name, p)
		}
	}
	rep, text, err := doctorJSON(t)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, text)
	}
	if !slices.ContainsFunc(agentIssues(rep), func(is doctorIssue) bool {
		return strings.Contains(is.Problem, "binding probe-judge ") && strings.Contains(is.Problem, "does not resolve")
	}) {
		t.Errorf("no does-not-resolve issue for probe-judge in %+v", rep.Issues)
	}
}

func fileText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func agentIssues(rep doctorReport) []doctorIssue {
	var out []doctorIssue
	for _, is := range rep.Issues {
		if is.Check == "agents" {
			out = append(out, is)
		}
	}
	return out
}

func assertUnchanged(t *testing.T, dir string, before map[string]string) {
	t.Helper()
	if d := sameDigest(before, digest(t, dir)); len(d) > 0 {
		t.Errorf("doctor changed the repo: %v", d)
	}
	if st := gittest.Git(t, dir, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Errorf("git status not clean:\n%s", st)
	}
}

func TestDoctorReportsAMissingBindingAndChangesNothing(t *testing.T) {
	f := newDoctorFixture(t)
	writeProbeWorkflow(t, f.dir, answeringAgent(t), missingAgent)
	before := digest(t, f.dir)
	rep, text, err := doctorJSON(t)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, text)
	}
	assertUnchanged(t, f.dir, before)
	if len(agentIssues(rep)) != len(rep.Issues) {
		t.Errorf("issues beyond the agents check: %+v", rep.Issues)
	}
	var judge *doctorIssue
	for _, is := range agentIssues(rep) {
		if strings.Contains(is.Problem, "binding probe-judge ") {
			judge = &is
		}
	}
	if judge == nil {
		t.Fatalf("no agents issue for probe-judge in %+v", rep.Issues)
	}
	for _, w := range []string{"is missing on this machine", "does not resolve", "executable file not found", "workflow probe gate review (judge)"} {
		if !strings.Contains(judge.Problem, w) {
			t.Errorf("problem %q lacks %q", judge.Problem, w)
		}
	}
	if !strings.Contains(judge.Fix, "agents.local.toml") || !strings.Contains(judge.Fix, "install "+missingAgent) {
		t.Errorf("fix %q", judge.Fix)
	}
	if judge.Resolve != resolveAgentSetup {
		t.Errorf("resolve %q, want %q: %+v", judge.Resolve, resolveAgentSetup, judge)
	}
	out, _ := run(t, "", "doctor", "--resolve", "--json")
	var res resolveReport
	if jerr := json.Unmarshal([]byte(out), &res); jerr != nil {
		t.Fatalf("doctor --resolve --json: %v\n%s", jerr, out)
	}
	if !slices.ContainsFunc(res.Left, func(l resolveLeft) bool {
		return l.Check == "agents" && strings.Contains(l.Problem, "probe-judge") && l.Why == leftAgent
	}) || slices.ContainsFunc(res.Actions, func(a resolveAction) bool { return a.Check == "agents" }) {
		t.Errorf("--resolve = %+v, want the missing binding left as %q and no agents action", res, leftAgent)
	}
	assertUnchanged(t, f.dir, before)
	if !strings.Contains(text, "agents: binding probe-judge ") {
		t.Errorf("text output lacks the issue:\n%s", text)
	}
	if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.HasPrefix(n, "agents: probe-coder ok (") }) {
		t.Errorf("the answering performer is not ok: %v", rep.Notes)
	}
}

func TestDoctorReportsAMissingPathAndAMissingPerformer(t *testing.T) {
	f := newDoctorFixture(t)
	judge := answeringAgent(t) + " --ext /nonexistent/x.ts"
	writeProbeWorkflow(t, f.dir, missingAgent, judge)
	rep, _, err := doctorJSON(t)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("exit %d, want 1 (%v)", ExitCodeOf(err), err)
	}
	issues := agentIssues(rep)
	if !slices.ContainsFunc(issues, func(is doctorIssue) bool {
		return strings.Contains(is.Problem, "binding probe-judge ") && strings.Contains(is.Problem, `path "/nonexistent/x.ts" its command names does not exist`)
	}) {
		t.Errorf("no missing-path issue in %+v", issues)
	}
	if !slices.ContainsFunc(issues, func(is doctorIssue) bool {
		return strings.Contains(is.Problem, "binding probe-coder ") && strings.Contains(is.Problem, "workflow probe state work (performer)")
	}) {
		t.Errorf("no missing-performer issue in %+v", issues)
	}
}

func TestDoctorReportsABindingThatDoesNotAnswer(t *testing.T) {
	cases := []struct {
		name, body, want string
		timeout          time.Duration
	}{
		{"signed out", "echo 'Not logged in' >&2\nexit 1\n", "Not logged in", 0},
		{"hangs", "sleep 5\n", "context deadline exceeded", 300 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.timeout > 0 {
				prev := agentProbeTimeout
				agentProbeTimeout = tc.timeout
				t.Cleanup(func() { agentProbeTimeout = prev })
			}
			f := newDoctorFixture(t)
			writeProbeWorkflow(t, f.dir, answeringAgent(t), fakeAgent(t, tc.body))
			before := digest(t, f.dir)
			rep, _, err := doctorJSON(t)
			if ExitCodeOf(err) != 1 {
				t.Fatalf("exit %d, want 1 (%v)", ExitCodeOf(err), err)
			}
			assertUnchanged(t, f.dir, before)
			var judge *doctorIssue
			for _, is := range agentIssues(rep) {
				if strings.Contains(is.Problem, "binding probe-judge ") {
					judge = &is
				}
			}
			if judge == nil {
				t.Fatalf("no agents issue for probe-judge in %+v", rep.Issues)
			}
			for _, w := range []string{"does not answer a probe", tc.want, "workflow probe gate review (judge)"} {
				if !strings.Contains(judge.Problem, w) {
					t.Errorf("problem %q lacks %q", judge.Problem, w)
				}
			}
			if !strings.Contains(judge.Fix, "/claude once by hand") {
				t.Errorf("fix %q", judge.Fix)
			}
		})
	}
}

func TestDoctorReportsABindingThatCannotSignInWhenDispatched(t *testing.T) {
	t.Setenv("PROBE_SIGNIN", "signed-in-value")
	f := newDoctorFixture(t)
	writeProbeWorkflow(t, f.dir, answeringAgent(t), fakeAgent(t, "[ -n \"$PROBE_SIGNIN\" ] || { echo 'Authentication required' >&2; exit 1; }\ncat >/dev/null\necho '{\"result\":\"ok\"}'\n"))
	before := digest(t, f.dir)
	rep, text, err := doctorJSON(t)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, text)
	}
	assertUnchanged(t, f.dir, before)
	issues := agentIssues(rep)
	if len(issues) != 1 {
		t.Fatalf("agents issues %+v, want one for probe-judge", issues)
	}
	is := issues[0]
	for _, w := range []string{"binding probe-judge ", "cannot sign in when dispatched", "Authentication required", "workflow probe gate review (judge)"} {
		if !strings.Contains(is.Problem, w) {
			t.Errorf("problem %q lacks %q", is.Problem, w)
		}
	}
	if strings.Contains(is.Problem, "does not answer a probe") {
		t.Errorf("problem %q reports a binding that answers in the shell as not answering", is.Problem)
	}
	if !strings.Contains(is.Fix, "ANTHROPIC_API_KEY") {
		t.Errorf("fix %q does not name the harness's sign-in variable", is.Fix)
	}
	if is.Resolve != resolveAgentSetup {
		t.Errorf("resolve %q, want %q", is.Resolve, resolveAgentSetup)
	}
}

func TestDoctorReportsAGrokDaemonThatDoesNotStartWhenDispatched(t *testing.T) {
	for _, tc := range []struct{ name, redirect string }{
		{"on stderr", " >&2"},
		{"on stdout only", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PROBE_SIGNIN", "signed-in-value")
			f := newDoctorFixture(t)
			judge := fakeGrok(t, "[ -n \"$PROBE_SIGNIN\" ] || { echo 'grok: the new daemon did not start (log: /tmp/grokd/daemon-7-ab.log)'"+tc.redirect+"; exit 1; }\nprintf '{\"text\":\"ok\"}'\n")
			writeProbeWorkflow(t, f.dir, answeringAgent(t), judge)
			before := digest(t, f.dir)
			rep, text, err := doctorJSON(t)
			if ExitCodeOf(err) != 1 {
				t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, text)
			}
			assertUnchanged(t, f.dir, before)
			issues := agentIssues(rep)
			if len(issues) != 1 {
				t.Fatalf("agents issues %+v, want one for probe-judge", issues)
			}
			is := issues[0]
			for _, w := range []string{"binding probe-judge ", "did not start", "/tmp/grokd/daemon-7-ab.log", "workflow probe gate review (judge)"} {
				if !strings.Contains(is.Problem, w) {
					t.Errorf("problem %q lacks %q", is.Problem, w)
				}
			}
			for _, w := range []string{"cannot sign in", "does not answer a probe"} {
				if strings.Contains(is.Problem, w) {
					t.Errorf("problem %q says %q for a daemon that did not start", is.Problem, w)
				}
			}
			for _, w := range []string{"/tmp/grokd/daemon-7-ab.log", "sandbox", "satelle doctor"} {
				if !strings.Contains(is.Fix, w) {
					t.Errorf("fix %q lacks %q", is.Fix, w)
				}
			}
			if is.Resolve != resolveAgentSetup {
				t.Errorf("resolve %q, want %q", is.Resolve, resolveAgentSetup)
			}
		})
	}
}

func TestDoctorReportsABindingSignedInThroughItsSignInVariableOk(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-key-value")
	f := newDoctorFixture(t)
	writeProbeWorkflow(t, f.dir, answeringAgent(t), fakeAgent(t, "[ -n \"$ANTHROPIC_API_KEY\" ] || { echo 'Authentication required' >&2; exit 1; }\ncat >/dev/null\necho '{\"result\":\"ok\"}'\n"))
	rep, text, err := doctorJSON(t)
	if err != nil {
		t.Fatalf("doctor: %v\n%s", err, text)
	}
	if is := agentIssues(rep); len(is) > 0 {
		t.Fatalf("agents issues %+v", is)
	}
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.HasPrefix(s, "agents: probe-judge ok (") }) {
		t.Errorf("no ok note for probe-judge in %v", rep.Notes)
	}
}

func TestDoctorReportsEveryAnsweringBindingOk(t *testing.T) {
	f := newDoctorFixture(t)
	coder, judge := answeringAgent(t), answeringAgent(t)
	writeProbeWorkflow(t, f.dir, coder, judge)
	rep, text, err := doctorJSON(t)
	if err != nil {
		t.Fatalf("doctor: %v\n%s", err, text)
	}
	if is := agentIssues(rep); len(is) > 0 {
		t.Fatalf("agents issues %+v", is)
	}
	for _, n := range []string{"agents: probe-judge ok (", "agents: probe-coder ok ("} {
		if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.HasPrefix(s, n) }) {
			t.Errorf("no note %q in %v", n, rep.Notes)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(text), "no issues") {
		t.Errorf("text does not end no issues:\n%s", text)
	}
	if in := fileText(t, coder+".stdin"); !strings.Contains(in, "Reply with the single word ok.") {
		t.Errorf("probe prompt not on stdin: %q", in)
	}
	if n := strings.Count(fileText(t, judge+".count"), "x"); n != 2 {
		t.Errorf("the judge, used by two gates, ran %d times over two doctor runs, want once a run (2)", n)
	}

	for _, p := range []string{coder + ".stdin", coder + ".count"} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	out, err := run(t, "", "doctor", "--no-probe")
	if err != nil {
		t.Fatalf("doctor --no-probe: %v\n%s", err, out)
	}
	if _, err := os.Stat(coder + ".stdin"); !os.IsNotExist(err) {
		t.Errorf("--no-probe started the agent")
	}
	if !strings.Contains(out, "agents: probe-coder resolves ("+coder+"); not probed (--no-probe)") {
		t.Errorf("no not-probed note:\n%s", out)
	}
}

func TestSessionStartWarnsAboutAMissingBindingWithoutProbing(t *testing.T) {
	f := newDoctorFixture(t)
	marker := filepath.Join(t.TempDir(), "probed")
	ran := fakeAgent(t, "touch "+marker+"\necho '{\"result\":\"ok\"}'\n")
	writeProbeWorkflow(t, f.dir, ran, missingAgent)
	start := time.Now()
	block, notice := sessionDoctor(f.dir, "claude")
	if d := time.Since(start); d > doctorHookBudget+time.Second {
		t.Errorf("session doctor took %s", d)
	}
	var lines []string
	for _, l := range strings.Split(block, "\n") {
		if strings.Contains(l, "probe-") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "  agents (") || !strings.Contains(lines[0], "probe-judge ("+missingAgent+")") {
		t.Fatalf("block lines naming a binding %q, want one agents line naming probe-judge:\n%s", lines, block)
	}
	if !strings.Contains(notice, "probe-judge") {
		t.Errorf("notice does not name the binding:\n%s", notice)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("session start probed an agent")
	}
	ctx, _, _ := hookContextText(t, f.dir)
	if !strings.Contains(ctx, "probe-judge") {
		t.Errorf("hook context lacks the warning:\n%s", ctx)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("the session-start hook probed an agent")
	}

	agents := filepath.Join(f.dir, ".satelle", "agents.toml")
	b, _ := os.ReadFile(agents)
	writeFile(t, agents, strings.Replace(string(b), "[agents.probe-judge]\ncommand = \""+missingAgent+"\"", "[agents.probe-judge]\ncommand = \""+missingTwo+"\"", 1))
	writeFile(t, agents, strings.Replace(fileText(t, agents), "[agents.probe-coder]\ncommand = \""+ran+"\"", "[agents.probe-coder]\ncommand = \""+missingAgent+"\"", 1))
	commitAll(t, f.dir, "two missing")
	block, _ = sessionDoctor(f.dir, "claude")
	lines = nil
	for _, l := range strings.Split(block, "\n") {
		if strings.Contains(l, "probe-") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "probe-coder ("+missingAgent+")") || !strings.Contains(lines[0], "probe-judge ("+missingTwo+")") {
		t.Fatalf("two missing bindings, want one agents line naming both: %q\n%s", lines, block)
	}
}

const (
	quotaRefusal    = "Individual quota reached for model x. Resets in 1h"
	capacityRefusal = "503 Service Unavailable: No capacity available for model x"
)

func writeFallbackWorkflow(t *testing.T, dir, judge string) {
	t.Helper()
	writeProbeWorkflow(t, dir, answeringAgent(t), judge)
	agents := filepath.Join(dir, ".satelle", "agents.toml")
	writeFile(t, agents, fileText(t, agents)+"fallback = \"probe-fallback\"\n\n[agents.probe-fallback]\ncommand = \""+answeringAgent(t)+"\"\ntools = [\"Read\", \"Grep\", \"Glob\"]\n")
	commitAll(t, dir, "probe fallback")
}

func seedSkip(t *testing.T, refusal string, at time.Time) (string, judgequota.Entry) {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	e, ok := judgequota.Book{Path: judgequota.Path(r.Runtime), Now: func() time.Time { return at }}.Refused("probe-judge", refusal)
	if !ok {
		t.Fatalf("refusal %q not recorded", refusal)
	}
	return r.Runtime, e
}

func notesWith(notes []string, s string) []string {
	var out []string
	for _, n := range notes {
		if strings.Contains(n, s) {
			out = append(out, n)
		}
	}
	return out
}

func TestDoctorClearsASkippedJudgeThatAnswers(t *testing.T) {
	for _, tc := range []struct{ why, refusal string }{{"quota", quotaRefusal}, {"capacity", capacityRefusal}} {
		t.Run(tc.why, func(t *testing.T) {
			f := newDoctorFixture(t)
			writeFallbackWorkflow(t, f.dir, answeringAgent(t))
			runtime, e := seedSkip(t, tc.refusal, time.Now())
			path := judgequota.Path(runtime)
			out, err := run(t, "", "doctor", "--json")
			if err != nil {
				t.Fatalf("doctor: %v\n%s", err, out)
			}
			var rep doctorReport
			if err := json.Unmarshal([]byte(out), &rep); err != nil {
				t.Fatalf("doctor --json: %v\n%s", err, out)
			}
			cleared := notesWith(rep.Notes, "agents: probe-judge answered its probe, so doctor cleared its "+tc.why+" skip")
			if len(cleared) != 1 {
				t.Fatalf("cleared notes %q in %v", cleared, rep.Notes)
			}
			for _, w := range []string{"until " + e.Until.UTC().Format(time.RFC3339), "judge-quota.json", "instead of fallback probe-fallback"} {
				if !strings.Contains(cleared[0], w) {
					t.Errorf("note %q lacks %q", cleared[0], w)
				}
			}
			if n := notesWith(rep.Notes, "probe-judge is skipped for"); len(n) > 0 {
				t.Errorf("skip note still printed: %q", n)
			}
			if es := judgequota.Load(path); len(es) != 0 {
				t.Errorf("entries left: %+v", es)
			}
			if _, skipped := (judgequota.Book{Path: path}).Until("probe-judge"); skipped {
				t.Error("the next gate still sends probe-judge to its fallback")
			}
		})
	}
}

func TestDoctorLeavesTheSkipOfAJudgeThatDoesNotAnswer(t *testing.T) {
	for _, tc := range []struct{ name, why, refusal, judge, issue string }{
		{"refuses for quota", "quota", quotaRefusal, "echo '" + quotaRefusal + "' >&2\nexit 1\n", "does not answer a probe"},
		{"refuses for capacity", "capacity", capacityRefusal, "echo '" + capacityRefusal + "' >&2\nexit 1\n", "does not answer a probe"},
		{"fails dispatched auth", "quota", quotaRefusal, "[ -n \"$PROBE_SIGNIN\" ] || { echo 'Authentication required' >&2; exit 1; }\ncat >/dev/null\necho '{\"result\":\"ok\"}'\n", "cannot sign in when dispatched"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PROBE_SIGNIN", "signed-in-value")
			f := newDoctorFixture(t)
			writeFallbackWorkflow(t, f.dir, fakeAgent(t, tc.judge))
			runtime, _ := seedSkip(t, tc.refusal, time.Now())
			before := digest(t, runtime)
			rep, text, err := doctorJSON(t)
			if ExitCodeOf(err) != 1 {
				t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, text)
			}
			if d := sameDigest(before, digest(t, runtime)); len(d) > 0 {
				t.Errorf("doctor changed the runtime dir: %v", d)
			}
			if !slices.ContainsFunc(agentIssues(rep), func(is doctorIssue) bool {
				return strings.Contains(is.Problem, "binding probe-judge ") && strings.Contains(is.Problem, tc.issue)
			}) {
				t.Errorf("no agents issue %q for probe-judge in %+v", tc.issue, rep.Issues)
			}
			if n := notesWith(rep.Notes, "agents: probe-judge is skipped for "+tc.why+" until"); len(n) != 1 {
				t.Errorf("skip notes %q in %v", n, rep.Notes)
			}
			if n := notesWith(rep.Notes, "cleared"); len(n) > 0 {
				t.Errorf("cleared note printed: %q", n)
			}
		})
	}
}

func TestDoctorWithoutProbingLeavesTheSkip(t *testing.T) {
	f := newDoctorFixture(t)
	marker := filepath.Join(t.TempDir(), "probed")
	writeFallbackWorkflow(t, f.dir, fakeAgent(t, "touch "+marker+"\ncat >/dev/null\necho '{\"result\":\"ok\"}'\n"))
	runtime, _ := seedSkip(t, quotaRefusal, time.Now())
	before := digest(t, runtime)

	out, err := run(t, "", "doctor", "--no-probe")
	if err != nil {
		t.Fatalf("doctor --no-probe: %v\n%s", err, out)
	}
	if !strings.Contains(out, "agents: probe-judge is skipped for quota until") {
		t.Errorf("no skip note:\n%s", out)
	}
	if strings.Contains(out, "cleared") {
		t.Errorf("--no-probe printed a cleared note:\n%s", out)
	}
	if d := sameDigest(before, digest(t, runtime)); len(d) > 0 {
		t.Errorf("--no-probe changed the runtime dir: %v", d)
	}

	sessionDoctor(f.dir, "claude")
	if d := sameDigest(before, digest(t, runtime)); len(d) > 0 {
		t.Errorf("session start changed the runtime dir: %v", d)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("a doctor run without probing started the judge")
	}
}

func TestDoctorWritesNoQuotaFileForAnUnskippedJudge(t *testing.T) {
	t.Run("no entry", func(t *testing.T) {
		f := newDoctorFixture(t)
		writeFallbackWorkflow(t, f.dir, answeringAgent(t))
		r, err := findRepo("")
		if err != nil {
			t.Fatal(err)
		}
		rep, text, err := doctorJSON(t)
		if err != nil {
			t.Fatalf("doctor: %v\n%s", err, text)
		}
		if _, err := os.Stat(judgequota.Path(r.Runtime)); !os.IsNotExist(err) {
			t.Errorf("doctor wrote %s: %v", judgequota.Path(r.Runtime), err)
		}
		if n := notesWith(rep.Notes, "cleared"); len(n) > 0 {
			t.Errorf("cleared note printed: %q", n)
		}
	})
	t.Run("expired entry", func(t *testing.T) {
		f := newDoctorFixture(t)
		writeFallbackWorkflow(t, f.dir, answeringAgent(t))
		runtime, e := seedSkip(t, quotaRefusal, time.Now().Add(-2*time.Hour))
		if !e.Until.Before(time.Now()) {
			t.Fatalf("seeded entry is active: %+v", e)
		}
		before := digest(t, runtime)
		rep, text, err := doctorJSON(t)
		if err != nil {
			t.Fatalf("doctor: %v\n%s", err, text)
		}
		if d := sameDigest(before, digest(t, runtime)); len(d) > 0 {
			t.Errorf("doctor changed the runtime dir: %v", d)
		}
		if n := notesWith(rep.Notes, "cleared"); len(n) > 0 {
			t.Errorf("cleared note printed: %q", n)
		}
	})
}
