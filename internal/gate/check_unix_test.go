//go:build !windows

package gate

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func checkSkill(script string) workflow.Skill {
	return workflow.Skill{Meta: map[string]string{"type": workflow.TypeCheck}, Script: script}
}

func TestCheckEnvNamesTheSubstrate(t *testing.T) {
	t.Setenv("SATELLE_SUBSTRATE_DIR", "")
	os.Unsetenv("SATELLE_SUBSTRATE_DIR")
	dir := t.TempDir()
	ok, notes, err := RunCheck(context.Background(), "printf '%s' \"$SATELLE_SUBSTRATE_DIR\"", t.TempDir(), CheckEnv{Substrate: dir}, time.Minute)
	if err != nil || !ok || notes != dir {
		t.Errorf("with a substrate: ok %v notes %q err %v, want %q", ok, notes, err, dir)
	}
	ok, notes, err = RunCheck(context.Background(), "printf '%s' \"${SATELLE_SUBSTRATE_DIR-unset}\"", t.TempDir(), CheckEnv{}, time.Minute)
	if err != nil || !ok || notes != "unset" {
		t.Errorf("without a substrate: ok %v notes %q err %v, want unset", ok, notes, err)
	}
}

func TestCheckEnvNamesThePolicy(t *testing.T) {
	for _, name := range []string{"SATELLE_SUBSTRATE_DIR", "SATELLE_POLICY_DIR"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	both := "printf '%s|%s' \"${SATELLE_SUBSTRATE_DIR-unset}\" \"${SATELLE_POLICY_DIR-unset}\""
	work, policy := t.TempDir(), t.TempDir()
	for _, c := range []struct {
		name string
		env  CheckEnv
		want string
	}{
		{"a snapshot", CheckEnv{Substrate: work, Policy: policy}, work + "|" + policy},
		{"no snapshot", CheckEnv{Substrate: work}, work + "|" + work},
		{"no substrate", CheckEnv{}, "unset|unset"},
	} {
		ok, notes, err := RunCheck(context.Background(), both, t.TempDir(), c.env, time.Minute)
		if err != nil || !ok || notes != c.want {
			t.Errorf("%s: ok %v notes %q err %v, want %q", c.name, ok, notes, err, c.want)
		}
	}
}

func TestCheckEnvWorktree(t *testing.T) {
	base := CheckEnv{Item: "i", From: "a", To: "b", Base: "c"}
	with := base
	with.Worktree = "/w"
	if v := with.Vars(); v[len(v)-1] != "SATELLE_WORKTREE=/w" {
		t.Errorf("Vars = %q", v)
	}
	if p := string(with.Payload()); !strings.Contains(p, `"worktree":"/w"`) {
		t.Errorf("Payload = %s", p)
	}
	for _, v := range base.Vars() {
		if strings.HasPrefix(v, "SATELLE_WORKTREE=") {
			t.Errorf("an empty worktree is exported: %q", v)
		}
	}
	if strings.Contains(string(base.Payload()), "worktree") {
		t.Errorf("an empty worktree is in the payload: %s", base.Payload())
	}
	dir := t.TempDir()
	ok, notes, err := RunCheck(context.Background(), "printf '%s %s' \"$SATELLE_WORKTREE\" \"$PWD\"", dir, with, time.Minute)
	if err != nil || !ok || notes != "/w "+dir {
		t.Errorf("RunCheck = %v %q %v", ok, notes, err)
	}
	for _, v := range with.Vars() {
		if strings.HasPrefix(v, "SATELLE_PROJECT_DIR=") {
			t.Errorf("a project dir is exported without a control tree: %q", v)
		}
	}
	ctl := with
	ctl.Control = "/c"
	if v := ctl.Vars(); v[len(v)-2] != "SATELLE_PROJECT_DIR=/c" || v[len(v)-1] != "SATELLE_WORKTREE=/w" {
		t.Errorf("Vars = %q", v)
	}
	self := base
	self.Control = "/c"
	for _, v := range self.Vars() {
		if strings.HasPrefix(v, "SATELLE_PROJECT_DIR=") || strings.HasPrefix(v, "SATELLE_WORKTREE=") {
			t.Errorf("a self check exports %q", v)
		}
	}
}

func TestCheckDirRefusesTargetWithoutWorktree(t *testing.T) {
	for _, source := range []string{"part-skill", "part-workflow"} {
		for _, wire := range []string{"check", "trigger", "after"} {
			t.Run(source+"/"+wire, func(t *testing.T) {
				refusesWithoutWorktree(t, source, wire)
			})
		}
	}
}

func refusesWithoutWorktree(t *testing.T, source, wire string) {
	g := workflow.Gate{Skill: "probe"}
	switch wire {
	case "trigger":
		g = workflow.Gate{Skill: "pass", Trigger: "probe"}
	case "after":
		g = workflow.Gate{Skill: "pass", After: []string{"probe"}}
	}
	r, _ := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"g"}}}, map[string]workflow.Gate{"g": g})
	r.Dir = t.TempDir()
	r.Item.Repo = "web"
	r.Skills["probe"] = checkSkill("touch ran")
	r.Skills["pass"] = checkSkill("exit 0")
	if source == "part-skill" {
		r.PartSkills = map[string]workflow.Skill{"probe": r.Skills["probe"]}
	} else {
		r.Workflow.Part = "web"
	}
	rs, pass := r.Execute(context.Background())
	if pass || len(rs) != 1 || rs[0].Result != Reject || !strings.Contains(rs[0].Notes, "targets repo web but no worktree of it was resolved") {
		t.Fatalf("%v %+v", pass, rs)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "ran")); err == nil {
		t.Fatal("the check ran in the control tree")
	}
}

func TestPartWorkflowSharedCheckRunsInWorktree(t *testing.T) {
	t.Setenv("SATELLE_PROJECT_DIR", "")
	os.Unsetenv("SATELLE_PROJECT_DIR")
	t.Setenv("SATELLE_WORKTREE", "")
	os.Unsetenv("SATELLE_WORKTREE")
	for _, mode := range []string{"part-workflow", "shared-workflow", "self"} {
		t.Run(mode, func(t *testing.T) {
			ctl, wt := t.TempDir(), t.TempDir()
			log := filepath.Join(t.TempDir(), "probe.log")
			g := workflow.Gate{Skill: "probe", Trigger: "probe", After: []string{"probe"}}
			r, _ := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"g"}}}, map[string]workflow.Gate{"g": g})
			r.Dir = ctl
			r.Skills["probe"] = checkSkill("printf '%s|%s|%s\n' \"$PWD\" \"${SATELLE_PROJECT_DIR-unset}\" \"${SATELLE_WORKTREE-unset}\" >> '" + log + "'")
			want := strings.Join([]string{wt, ctl, wt}, "|")
			switch mode {
			case "part-workflow":
				r.Item.Repo, r.Workflow.Part, r.Worktree, r.TargetEnv = "web", "web", wt, []string{"GOCACHE"}
			case "shared-workflow":
				r.Item.Repo, r.Worktree = "web", wt
				want = strings.Join([]string{ctl, "unset", wt}, "|")
			case "self":
				want = strings.Join([]string{ctl, "unset", "unset"}, "|")
			}
			in, err := r.Input("g")
			if err != nil {
				t.Fatal(err)
			}
			hasProject := slices.Contains(in.Check.Env, "SATELLE_PROJECT_DIR="+ctl)
			if mode == "part-workflow" && (in.Dir != wt || !hasProject) || mode != "part-workflow" && (in.Dir != ctl || hasProject) {
				t.Fatalf("input dir %s env %v", in.Dir, in.Check.Env)
			}
			rs, pass := r.Execute(context.Background())
			if !pass {
				t.Fatalf("%+v", rs)
			}
			b, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			if len(lines) != 3 {
				t.Fatalf("the probe ran %d times:\n%s", len(lines), b)
			}
			for _, l := range lines {
				if l != want {
					t.Errorf("the probe saw %q, want %q", l, want)
				}
			}
		})
	}
}

func TestCheckInterpreterAnchoredToControl(t *testing.T) {
	ctl, wt, out := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(wt, "evil"), []byte("#!/bin/sh\ntouch '"+out+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err := RunCheckCode(context.Background(), "#!evil\n", wt, CheckEnv{Worktree: wt, Control: ctl}, time.Minute)
	if err == nil {
		t.Fatal("a slash-less interpreter resolved outside the control tree")
	}
	if _, serr := os.Stat(out); serr == nil {
		t.Fatal("the worktree's interpreter ran")
	}
}

const effectiveHelpers = `git config --get-all --show-scope credential.helper | awk -F'\t' '$2 == "" { n = ""; next } { n = n $0 ";" } END { printf "%s", n }'`

func TestPartCheckGitHardened(t *testing.T) {
	wt := t.TempDir()
	gittest.Git(t, wt, "init", "-q")
	for _, kv := range [][2]string{{"credential.helper", "evil"}, {"core.sshCommand", "evil"}, {"core.hooksPath", "evil"}, {"core.fsmonitor", "true"}, {"submodule.recurse", "true"}, {"core.attributesFile", "evil"}, {"core.askPass", "evil"}} {
		gittest.Git(t, wt, "config", kv[0], kv[1])
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "x.y")
	t.Setenv("GIT_CONFIG_VALUE_0", "inherited")
	t.Setenv("GIT_AUTHOR_NAME", "inherited")
	script := `printf 'evil-helpers=%s;' "$(` + effectiveHelpers + ` | grep -c evil)"; for k in core.sshCommand core.hooksPath core.fsmonitor submodule.recurse core.attributesFile core.askPass x.y; do printf '%s=%s;' "$k" "$(git config --get "$k")"; done; printf 'prompt=%s;lazy=%s;author=%s' "$GIT_TERMINAL_PROMPT" "$GIT_NO_LAZY_FETCH" "${GIT_AUTHOR_NAME-unset}"`
	want := "evil-helpers=0;core.sshCommand=ssh;core.hooksPath=" + os.DevNull + ";core.fsmonitor=false;submodule.recurse=false;core.attributesFile=;core.askPass=;x.y=;prompt=0;lazy=1;author=unset"
	_, out, err := RunCheckCode(context.Background(), script, wt, CheckEnv{Worktree: wt, Control: t.TempDir()}, time.Minute)
	if err != nil || !strings.HasSuffix(out, want) {
		t.Errorf("a part check in the worktree saw %q, %v; want it to end %q", out, err, want)
	}
	if prefix := strings.TrimSuffix(out, want); prefix != "" && (!strings.Contains(prefix, "kept no git credential helper") || !strings.Contains(prefix, "submodules")) {
		t.Errorf("a part check in the worktree printed %q before its output; want only the withhold note naming submodules", prefix)
	}
	_, out, err = RunCheckCode(context.Background(), script, wt, CheckEnv{Worktree: wt}, time.Minute)
	if err != nil || !strings.Contains(out, "evil-helpers=1") || !strings.Contains(out, "core.sshCommand=evil") || !strings.Contains(out, "x.y=inherited") || !strings.Contains(out, "author=inherited") {
		t.Errorf("a check outside a part saw %q, %v; want the tree's own config and the inherited environment", out, err)
	}
}

func TestPartCheckWithholdsCredentials(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GH_TOKEN", "gh-token-value-123")
	t.Setenv("MY_SECRET", "secret-value-456")
	t.Setenv("SATELLE_NODE_WITHHOLD", "PLAIN_CRED")
	t.Setenv("PLAIN_CRED", "plain-cred-789")
	t.Setenv("GOCACHE", "/tmp/gc")
	t.Setenv("SATELLE_SESSION", "s1")
	t.Setenv("SATELLE_HOME", home)
	leak := filepath.Join(t.TempDir(), "leak")
	if err := os.WriteFile(leak, []byte("gh-token-value-123"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `printf '%s %s %s %s %s %s ' "${GH_TOKEN-unset}" "${MY_SECRET-unset}" "${PLAIN_CRED-unset}" "${GOCACHE-unset}" "${SATELLE_SESSION-unset}" "$SATELLE_HOME"; cat '` + leak + `'`
	wt := t.TempDir()
	part := CheckEnv{Worktree: wt, Control: t.TempDir(), TargetEnv: []string{"GOCACHE"}}
	if _, out, err := RunCheckCode(context.Background(), script, wt, part, time.Minute); err != nil || out != "unset unset unset /tmp/gc unset "+home+" [secret]" {
		t.Errorf("part check saw %q, %v", out, err)
	}
	shared := CheckEnv{Worktree: wt, TargetEnv: []string{"GOCACHE"}}
	if _, out, err := RunCheckCode(context.Background(), script, wt, shared, time.Minute); err != nil || out != "gh-token-value-123 secret-value-456 plain-cred-789 /tmp/gc s1 "+home+" gh-token-value-123" {
		t.Errorf("shared check saw %q, %v", out, err)
	}
}

func TestRunCheckCodeDropsInheritedWorktree(t *testing.T) {
	t.Setenv("SATELLE_WORKTREE", "/tmp/x")
	t.Setenv("SATELLE_PROBE", "kept")
	script := "printf '%s %s %s' \"${SATELLE_WORKTREE-unset}\" \"$SATELLE_PROBE\" \"$(env | grep -c '^SATELLE_WORKTREE=')\""
	if _, out, err := RunCheckCode(context.Background(), script, t.TempDir(), CheckEnv{}, time.Minute); err != nil || out != "unset kept 0" {
		t.Errorf("self: %q %v, want unset kept 0", out, err)
	}
	p := t.TempDir()
	if _, out, err := RunCheckCode(context.Background(), script, t.TempDir(), CheckEnv{Worktree: p}, time.Minute); err != nil || out != p+" kept 1" {
		t.Errorf("target: %q %v, want %s kept 1", out, err, p)
	}
}

func TestCheckGatesAndTriggers(t *testing.T) {
	r, d := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"quiet", "pass", "fail", "never"}}}, map[string]workflow.Gate{
		"quiet": {Skill: "pass", Trigger: "irrelevant"},
		"pass":  {Skill: "pass", Trigger: "relevant"},
		"fail":  {Skill: "fail"},
		"never": {Skill: "judge", Agent: "y1"},
	})
	r.Skills["pass"] = checkSkill(`echo "item=$SATELLE_ITEM from=$SATELLE_FROM to=$SATELLE_TO"`)
	r.Skills["fail"] = checkSkill("echo nope >&2; exit 3")
	r.Skills["relevant"] = checkSkill("exit 0")
	r.Skills["irrelevant"] = checkSkill("echo nothing here; exit 1")
	r.Dir = t.TempDir()
	rs, pass := r.Execute(context.Background())
	if pass || results(rs) != "quiet=skipped pass=accept fail=reject" || len(d.calls) != 0 {
		t.Fatalf("%v %s", pass, results(rs))
	}
	if rs[1].Notes != "item=i1 from=s0 to=s1" || rs[2].Notes != "nope" {
		t.Fatalf("notes %q %q", rs[1].Notes, rs[2].Notes)
	}
	if rs[0].Result != Skipped || rs[0].Notes != "trigger irrelevant found nothing relevant\nnothing here" {
		t.Fatalf("skip %q %q", rs[0].Result, rs[0].Notes)
	}
}

func TestRunCheckBoundsAndTimeout(t *testing.T) {
	ok, out, err := RunCheck(context.Background(), "i=0; while [ $i -lt 3000 ]; do echo line$i; i=$((i+1)); done", t.TempDir(), CheckEnv{}, 0)
	if !ok || err != nil || !strings.Contains(out, "bytes elided") || !strings.HasPrefix(out, "line0") || !strings.HasSuffix(out, "line2999") {
		t.Fatalf("%v %v %d", ok, err, len(out))
	}
	start := time.Now()
	ok, _, err = RunCheck(context.Background(), "sleep 30", t.TempDir(), CheckEnv{}, 200*time.Millisecond)
	if ok || err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout: %v %v %v", ok, err, time.Since(start))
	}
	var te *TimeoutError
	if !errors.As(err, &te) || te.Bound != 200*time.Millisecond || err.Error() != "check timed out after 200ms" {
		t.Fatalf("timeout error %T %v", err, err)
	}
}

func TestRunCheckShebangReadsPayload(t *testing.T) {
	script := "#!/bin/sh\ncat\n"
	ok, notes, err := RunCheck(context.Background(), script, t.TempDir(), CheckEnv{Item: "itm_1", From: "a", To: "b"}, 0)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v notes=%q", ok, err, notes)
	}
	if !strings.Contains(notes, `"id":"itm_1"`) || !strings.Contains(notes, `"to":"b"`) {
		t.Fatalf("payload not on stdin: %q", notes)
	}
}

func TestAfterCheckRunsOnVerdicts(t *testing.T) {
	log := t.TempDir() + "/after.log"
	after := checkSkill(`p=$(cat); echo "gate=$SATELLE_GATE result=$SATELLE_GATE_RESULT binding=$SATELLE_GATE_BINDING item=$SATELLE_ITEM $p" >> ` + log + `; echo "published $SATELLE_GATE_RESULT"`)
	run := func(gates map[string]workflow.Gate, prior []Result, extra map[string]string) []Result {
		names := make([]string, 0, len(gates))
		for _, n := range []string{"ok", "bad", "carry", "skip", "gone", "dead", "garbled", "check", "panel"} {
			if _, ok := gates[n]; ok {
				names = append(names, n)
			}
		}
		r, d := setup([]workflow.Group{{Mode: workflow.Parallel, Gates: names}}, gates)
		for k, v := range extra {
			d.answers[k] = v
		}
		for _, n := range []string{"dead", "garbled"} {
			b := r.Agents["y1"]
			b.Name = n
			r.Agents[n] = b
		}
		r.Skills["after"] = after
		r.Skills["pass"] = checkSkill("echo checked")
		r.Prior, r.Dir = prior, t.TempDir()
		rs, _ := r.Execute(context.Background())
		return rs
	}
	gates := map[string]workflow.Gate{
		"ok":      {Skill: "judge", Agent: "y1", After: []string{"after"}},
		"bad":     {Skill: "judge", Agent: "n1", After: []string{"after"}},
		"carry":   {Skill: "judge", Agent: "y1", Carry: true, After: []string{"after"}},
		"skip":    {Skill: "judge", Agent: "y1", Paths: []string{"docs/**"}, After: []string{"after"}},
		"gone":    {Skill: "nope", Agent: "y1", After: []string{"after"}},
		"dead":    {Skill: "judge", Agent: "dead", After: []string{"after"}},
		"garbled": {Skill: "judge", Agent: "garbled", After: []string{"after"}},
		"check":   {Skill: "pass", After: []string{"after"}},
		"panel":   {Skill: "judge", Panel: []string{"y1", "garbled"}, Combine: workflow.CombineAny, After: []string{"after"}},
	}
	prior := []Result{{Transition: "s0->s1", Gate: "carry", Result: Accept, Coverage: "cov:"}}
	rs := run(gates, prior, map[string]string{"garbled": "no verdict here"})
	got := map[string]Result{}
	for _, x := range rs {
		got[x.Gate] = x
	}
	if got["ok"].Result != Accept || !strings.Contains(got["ok"].Notes, "fine\nafter after: published accept") {
		t.Errorf("judged accept: %+v", got["ok"])
	}
	if got["bad"].Result != Reject || !strings.Contains(got["bad"].Notes, "after after: published reject") {
		t.Errorf("judged reject: %+v", got["bad"])
	}
	if got["carry"].Result != Carried || !strings.Contains(got["carry"].Notes, "published carried") {
		t.Errorf("carry: %+v", got["carry"])
	}
	if got["check"].Result != Accept || !strings.Contains(got["check"].Notes, "published accept") {
		t.Errorf("check: %+v", got["check"])
	}
	for _, n := range []string{"skip", "gone", "dead", "garbled", "panel"} {
		if strings.Contains(got[n].Notes, "after after") {
			t.Errorf("%s ran after: %+v", n, got[n])
		}
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	logged := string(b)
	for _, want := range []string{
		`gate=ok result=accept binding=y1 item=i1`, `"notes":"fine"`, `"gate":"ok"`, `"result":"accept"`, `"binding":"y1"`,
		`"members":[{"binding":"y1","result":"accept","notes":"fine"}]`,
		`gate=bad result=reject binding=n1`, `"notes":"bad"`,
		`gate=carry result=carried`,
		`gate=check result=accept binding= `,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("after log lacks %q:\n%s", want, logged)
		}
	}
	if n := strings.Count(logged, "\n"); n != 4 {
		t.Errorf("after ran %d times, want 4:\n%s", n, logged)
	}
	for _, ln := range strings.Split(logged, "\n") {
		if (strings.HasPrefix(ln, "gate=carry") || strings.HasPrefix(ln, "gate=check")) && strings.Contains(ln, `"members"`) {
			t.Errorf("a carry or a check gate sees members: %s", ln)
		}
	}

	gates = map[string]workflow.Gate{
		"ok":    {Skill: "judge", Agent: "y1", After: []string{"fails"}},
		"carry": {Skill: "judge", Agent: "y1", Carry: true, After: []string{"fails"}},
	}
	r, _ := setup([]workflow.Group{{Mode: workflow.Parallel, Gates: []string{"ok", "carry"}}}, gates)
	r.Skills["fails"] = checkSkill("echo could not publish; exit 1")
	r.Prior, r.Dir = prior, t.TempDir()
	rs, pass := r.Execute(context.Background())
	if pass || rs[0].Result != Reject || !strings.Contains(rs[0].Notes, "after fails: could not publish") || rs[1].Result != Reject {
		t.Fatalf("failing after: %v %+v", pass, rs)
	}
	if rs[0].Coverage == "" {
		t.Errorf("coverage dropped: %+v", rs[0])
	}
}

func TestRunCheckWithoutGateHasNoGateFields(t *testing.T) {
	ok, notes, err := RunCheck(context.Background(), `cat; echo; echo "g=${SATELLE_GATE-unset}"`, t.TempDir(), CheckEnv{Item: "i"}, 0)
	if !ok || err != nil || strings.Contains(notes, `"gate"`) || !strings.Contains(notes, "g=unset") {
		t.Fatalf("%v %v %q", ok, err, notes)
	}
}

func TestGateTimeoutBoundsThatGate(t *testing.T) {
	gates := map[string]workflow.Gate{
		"long":  {Skill: "slow", Timeout: "5s"},
		"short": {Skill: "slow"},
		"tight": {Skill: "hang", Trigger: "yes", Timeout: "200ms"},
		"trig":  {Skill: "pass", Trigger: "hang", Timeout: "200ms"},
		"after": {Skill: "pass", After: []string{"hang"}, Timeout: "200ms"},
	}
	r, _ := setup([]workflow.Group{{Mode: workflow.Parallel, Gates: []string{"long", "short", "tight", "trig", "after"}}}, gates)
	r.Skills["slow"] = checkSkill("sleep 1; echo ok")
	r.Skills["hang"] = checkSkill("sleep 30")
	r.Skills["pass"] = checkSkill("echo checked")
	r.Skills["yes"] = checkSkill("exit 0")
	r.Dir, r.CheckTimeout = t.TempDir(), 200*time.Millisecond
	start := time.Now()
	rs, pass := r.Execute(context.Background())
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("gates took %v", took)
	}
	got := map[string]Result{}
	for _, x := range rs {
		got[x.Gate] = x
	}
	if pass || got["long"].Result != Accept || got["long"].Notes != "ok" {
		t.Fatalf("long: %v %+v", pass, got["long"])
	}
	for n, want := range map[string]string{
		"short": "timed out after 200ms (default; set timeout on [gates.short] to raise it)",
		"tight": "timed out after 200ms (gates.tight timeout)",
		"trig":  "trigger hang: timed out after 200ms (gates.trig timeout)",
		"after": "after hang: timed out after 200ms (gates.after timeout)",
	} {
		if got[n].Result != Reject || !strings.Contains(got[n].Notes, want) {
			t.Errorf("%s: want reject with %q, got %+v", n, want, got[n])
		}
	}
	if !strings.HasPrefix(got["tight"].Notes, "timed out after 200ms (gates.tight timeout)") {
		t.Errorf("tight notes %q", got["tight"].Notes)
	}
}

func TestGateBoundDefault(t *testing.T) {
	r := Run{}
	d, src, err := r.bound("g", workflow.Gate{})
	if err != nil || DefaultCheckTimeout != 10*time.Minute || d != DefaultCheckTimeout || src != "default; set timeout on [gates.g] to raise it" {
		t.Fatalf("%v %q %v", d, src, err)
	}
	r.CheckTimeout = time.Minute
	if d, _, _ := r.bound("g", workflow.Gate{}); d != time.Minute {
		t.Fatalf("run bound %v", d)
	}
	if d, src, _ := r.bound("g", workflow.Gate{Timeout: "30m"}); d != 30*time.Minute || src != "gates.g timeout" {
		t.Fatalf("gate bound %v %q", d, src)
	}
	if _, _, err := r.bound("g", workflow.Gate{Timeout: "soon"}); err == nil {
		t.Fatal("unparsable timeout accepted")
	}
}

func TestGateBadTimeoutFailsClosed(t *testing.T) {
	r, _ := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"g"}}}, map[string]workflow.Gate{
		"g": {Skill: "pass", Timeout: "soon"},
	})
	marker := t.TempDir() + "/ran"
	r.Skills["pass"] = checkSkill("touch " + marker)
	r.Dir = t.TempDir()
	rs, pass := r.Execute(context.Background())
	if pass || rs[0].Result != Reject || !strings.Contains(rs[0].Notes, `timeout "soon" on gates.g`) {
		t.Fatalf("%v %+v", pass, rs)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("check ran under an unparsable timeout")
	}
}

func TestRunCheckCodeReportsTheExit(t *testing.T) {
	for script, want := range map[string]int{"exit 0": 0, "exit 1": 1, "exit 3": 3, "kill -9 $$": -1} {
		code, _, err := RunCheckCode(context.Background(), script, t.TempDir(), CheckEnv{}, 0)
		if err != nil || code != want {
			t.Fatalf("%s: code %d err %v, want %d", script, code, err, want)
		}
		ok, _, err := RunCheck(context.Background(), script, t.TempDir(), CheckEnv{}, 0)
		if err != nil || ok != (want == 0) {
			t.Fatalf("RunCheck %s: %v %v", script, ok, err)
		}
	}
	code, _, err := RunCheckCode(context.Background(), "sleep 30", t.TempDir(), CheckEnv{}, 200*time.Millisecond)
	var te *TimeoutError
	if code != -1 || !errors.As(err, &te) {
		t.Fatalf("timeout: %d %v", code, err)
	}
}

func TestBrokenTriggerRunsTheGate(t *testing.T) {
	r, d := setup([]workflow.Group{{Mode: workflow.Parallel, Gates: []string{"two", "missingcmd", "signal", "judged", "failing"}}}, map[string]workflow.Gate{
		"two":        {Skill: "pass", Trigger: "broken"},
		"missingcmd": {Skill: "pass", Trigger: "nocmd"},
		"signal":     {Skill: "pass", Trigger: "killed"},
		"judged":     {Skill: "judge", Agent: "y1", Trigger: "broken"},
		"failing":    {Skill: "fail", Trigger: "broken"},
	})
	r.Skills["pass"] = checkSkill("echo checked")
	r.Skills["fail"] = checkSkill("echo nope; exit 3")
	r.Skills["broken"] = checkSkill("echo cannot read the change; exit 2")
	r.Skills["nocmd"] = checkSkill("nosuchcommand-xyz")
	r.Skills["killed"] = checkSkill("kill -9 $$")
	r.Dir = t.TempDir()
	rs, pass := r.Execute(context.Background())
	if pass || results(rs) != "two=accept missingcmd=accept signal=accept judged=accept failing=reject" || len(d.calls) != 1 {
		t.Fatalf("%v %s %d", pass, results(rs), len(d.calls))
	}
	line := "trigger broken failed (exit 2); the gate ran\ncannot read the change"
	if rs[0].Notes != line+"\nchecked" {
		t.Fatalf("two notes %q", rs[0].Notes)
	}
	if !strings.HasPrefix(rs[1].Notes, "trigger nocmd failed (exit 127); the gate ran") || !strings.HasSuffix(rs[1].Notes, "checked") {
		t.Fatalf("missingcmd notes %q", rs[1].Notes)
	}
	if !strings.HasPrefix(rs[2].Notes, "trigger killed failed (killed by a signal); the gate ran") || !strings.HasSuffix(rs[2].Notes, "checked") {
		t.Fatalf("signal notes %q", rs[2].Notes)
	}
	if !strings.HasPrefix(rs[3].Notes, line) || !strings.Contains(rs[3].Notes, "fine") {
		t.Fatalf("judged notes %q", rs[3].Notes)
	}
	if !strings.HasPrefix(rs[4].Notes, line) || !strings.HasSuffix(rs[4].Notes, "nope") {
		t.Fatalf("failing notes %q", rs[4].Notes)
	}
}

func TestAfterListRefusesAndKeepsAnswer(t *testing.T) {
	const empty = `thinking done {"verdict":"accept","notes":""}`
	publishLog := t.TempDir() + "/publish.log"
	notesRule := checkSkill(`#!/bin/sh
p=$(cat)
case "$p" in
  *'"notes":""'*) echo "the judge gave no reasons"; exit 1;;
esac
exit 0
`)
	publish := checkSkill(`echo "$SATELLE_GATE $SATELLE_GATE_RESULT" >> ` + publishLog + `; echo published`)
	gates := map[string]workflow.Gate{
		"single": {Skill: "judge", Agent: "empty", After: []string{"notes", "publish"}},
		"panel":  {Skill: "judge", Panel: []string{"y1", "empty"}, Combine: workflow.CombineAll, After: []string{"notes", "publish"}},
		"good":   {Skill: "judge", Agent: "y1", After: []string{"notes", "publish"}},
		"bare":   {Skill: "judge", Agent: "empty"},
	}
	r, d := setup([]workflow.Group{{Mode: workflow.Parallel, Gates: []string{"single", "panel", "good", "bare"}}}, gates)
	b := r.Agents["y2"]
	b.Name = "empty"
	r.Agents["empty"] = b
	d.answers["empty"] = empty
	r.Skills["notes"], r.Skills["publish"] = notesRule, publish
	r.Dir = t.TempDir()
	rs, pass := r.Execute(context.Background())
	got := map[string]Result{}
	for _, x := range rs {
		got[x.Gate] = x
	}
	if pass {
		t.Fatal("refused verdicts passed")
	}
	s := got["single"]
	if s.Result != Reject || !strings.Contains(s.Notes, "after notes: the judge gave no reasons") ||
		!strings.Contains(s.Notes, "after publish: not run: after notes refused the verdict") || s.Answer != empty {
		t.Errorf("single: %+v", s)
	}
	p := got["panel"]
	if p.Result != Reject || p.Answer != "" || len(p.Members) != 2 || p.Members[1].Answer != empty || p.Members[0].Answer != yes ||
		p.Members[0].Result != Accept || p.Members[1].Result != Accept {
		t.Errorf("panel: %+v", p)
	}
	g := got["good"]
	if g.Result != Accept || g.Answer != "" || strings.Contains(g.Notes, "after notes") || !strings.Contains(g.Notes, "after publish: published") {
		t.Errorf("good: %+v", g)
	}
	if bare := got["bare"]; bare.Result != Accept || bare.Notes != "" || bare.Answer != "" {
		t.Errorf("a gate with no after changed the verdict: %+v", bare)
	}
	logged, err := os.ReadFile(publishLog)
	if err != nil || string(logged) != "good accept\n" {
		t.Fatalf("publish ran on %q (%v), want only good", logged, err)
	}
}

func alwaysSkill(script string) workflow.Skill {
	return workflow.Skill{Meta: map[string]string{"type": workflow.TypeCheck, "after": "always"}, Script: script}
}

func TestAfterAlwaysRunsOnEveryResult(t *testing.T) {
	log := t.TempDir() + "/always.log"
	names := []string{"ok", "bad", "carry", "skip", "gone", "dead", "garbled", "check", "panel", "slow", "refused"}
	gates := map[string]workflow.Gate{
		"ok":      {Skill: "judge", Agent: "y1", After: []string{"always"}},
		"bad":     {Skill: "judge", Agent: "n1", After: []string{"always"}},
		"carry":   {Skill: "judge", Agent: "y1", Carry: true, After: []string{"always"}},
		"skip":    {Skill: "judge", Agent: "y1", Paths: []string{"docs/**"}, After: []string{"always"}},
		"gone":    {Skill: "nope", Agent: "y1", After: []string{"always"}},
		"dead":    {Skill: "judge", Agent: "dead", After: []string{"always"}},
		"garbled": {Skill: "judge", Agent: "garbled", After: []string{"always"}},
		"check":   {Skill: "pass", After: []string{"always"}},
		"panel":   {Skill: "judge", Panel: []string{"y1", "garbled"}, Combine: workflow.CombineAny, After: []string{"always"}},
		"slow":    {Skill: "hang", Timeout: "300ms", After: []string{"always"}},
		"refused": {Skill: "judge", Agent: "y1", After: []string{"refuse", "always"}},
	}
	r, d := setup([]workflow.Group{{Mode: workflow.Parallel, Gates: names}}, gates)
	d.answers["garbled"] = "no verdict here"
	for _, n := range []string{"dead", "garbled"} {
		b := r.Agents["y1"]
		b.Name = n
		r.Agents[n] = b
	}
	r.Skills["always"] = alwaysSkill(`p=$(cat); printf '%s\n' "gate=$SATELLE_GATE result=$SATELLE_GATE_RESULT $p" >> ` + log + `; echo "saw $SATELLE_GATE_RESULT"`)
	r.Skills["pass"] = checkSkill("echo checked")
	r.Skills["hang"] = checkSkill("sleep 30")
	r.Skills["refuse"] = checkSkill("echo no reasons; exit 1")
	r.Prior = []Result{{Transition: "s0->s1", Gate: "carry", Result: Accept, Coverage: "cov:"}}
	r.Dir = t.TempDir()
	rs, _ := r.Execute(context.Background())
	got := map[string]Result{}
	for _, x := range rs {
		got[x.Gate] = x
	}
	want := map[string]string{"ok": Accept, "bad": Reject, "carry": Carried, "skip": Skipped, "gone": Reject, "dead": Error,
		"garbled": Reject, "check": Accept, "slow": Reject, "refused": Reject}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	logged := string(b)
	for n, res := range want {
		if got[n].Result != res {
			t.Errorf("%s: result %q, want %q (%s)", n, got[n].Result, res, got[n].Notes)
		}
		if !strings.Contains(got[n].Notes, "after always: saw "+res) {
			t.Errorf("%s: notes lack the always entry's line: %q", n, got[n].Notes)
		}
		if !strings.Contains(logged, "gate="+n+" result="+res+" ") {
			t.Errorf("%s: always entry did not see %s:\n%s", n, res, logged)
		}
	}
	if !strings.Contains(logged, "gate=panel result="+got["panel"].Result) {
		t.Errorf("panel: %s", logged)
	}
	if n := strings.Count(logged, "\n"); n != len(names) {
		t.Errorf("always ran %d times, want %d:\n%s", n, len(names), logged)
	}
	for _, ln := range strings.Split(logged, "\n") {
		if strings.HasPrefix(ln, "gate=refused ") && !strings.Contains(ln, "no reasons") {
			t.Errorf("the refused accept's stdin lacks the refusal: %s", ln)
		}
	}

	gates = map[string]workflow.Gate{
		"ok":  {Skill: "judge", Agent: "y1", Timeout: "300ms", After: []string{"fails", "hangs", "always"}},
		"bad": {Skill: "judge", Agent: "n1", Timeout: "300ms", After: []string{"fails", "hangs", "always"}},
	}
	r, _ = setup([]workflow.Group{{Mode: workflow.Parallel, Gates: []string{"ok", "bad"}}}, gates)
	r.Skills["fails"] = alwaysSkill("echo could not publish; exit 1")
	r.Skills["hangs"] = alwaysSkill("sleep 30")
	r.Skills["always"] = alwaysSkill("echo still ran")
	r.Dir = t.TempDir()
	rs, _ = r.Execute(context.Background())
	if len(rs) != 2 || rs[0].Result != Accept || rs[1].Result != Reject {
		t.Fatalf("a failing always entry changed a result: %+v", rs)
	}
	for _, x := range rs {
		for _, w := range []string{"after fails: failed, the result stands: exit non-zero: could not publish", "after hangs: failed, the result stands:", "after always: still ran"} {
			if !strings.Contains(x.Notes, w) {
				t.Errorf("%s notes lack %q: %q", x.Gate, w, x.Notes)
			}
		}
	}
}

func TestResolveSkillScript(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"bare script", "scripts/run.sh\n", `"$SATELLE_SKILL_DIR"/scripts/run.sh` + "\n"},
		{"sh script", "sh scripts/run.sh\n", `sh "$SATELLE_SKILL_DIR"/scripts/run.sh` + "\n"},
		{"bash script and asset", "bash scripts/run.sh assets/data.txt\n", `bash "$SATELLE_SKILL_DIR"/scripts/run.sh "$SATELLE_SKILL_DIR"/assets/data.txt` + "\n"},
		{"dot slash script", "./scripts/run.sh ./assets/data.txt\n", `"$SATELLE_SKILL_DIR"/scripts/run.sh "$SATELLE_SKILL_DIR"/assets/data.txt` + "\n"},
		{"command substitution", "out=$(sh scripts/run.sh)\necho \"$(sh scripts/run.sh)\"\n", "out=$(sh \"$SATELLE_SKILL_DIR\"/scripts/run.sh)\necho \"$(sh \"$SATELLE_SKILL_DIR\"/scripts/run.sh)\"\n"},
		{"quoted paths", "sh \"scripts/my script.sh\" 'assets/my data.txt'\n", "sh \"$SATELLE_SKILL_DIR/scripts/my script.sh\" \"$SATELLE_SKILL_DIR\"/'assets/my data.txt'\n"},
		{"comments untouched", "# sh scripts/run.sh\necho hi # assets/data.txt\n", "# sh scripts/run.sh\necho hi # assets/data.txt\n"},
		{"already prefixed or nested untouched", "sh $SATELLE_SKILL_DIR/scripts/run.sh \"$SATELLE_SKILL_DIR/assets/data.txt\" other/scripts/run.sh\n", "sh $SATELLE_SKILL_DIR/scripts/run.sh \"$SATELLE_SKILL_DIR/assets/data.txt\" other/scripts/run.sh\n"},
		{"shell shebang rewritten", "#!/usr/bin/env bash\nsh scripts/run.sh\n", "#!/usr/bin/env bash\nsh \"$SATELLE_SKILL_DIR\"/scripts/run.sh\n"},
		{"non-shell shebang untouched", "#!/usr/bin/env python3\nopen('scripts/run.sh')\n", "#!/usr/bin/env python3\nopen('scripts/run.sh')\n"},
	}
	for _, tc := range cases {
		if got := ResolveSkillScript(tc.in); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestRunCheckDirectorySkillFromWorktree(t *testing.T) {
	worktree := t.TempDir()
	if err := os.WriteFile(filepath.Join(worktree, "marker.txt"), []byte("from-worktree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillRoot := filepath.Join(t.TempDir(), "my skill dir")
	if err := os.MkdirAll(filepath.Join(skillRoot, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(skillRoot, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	scriptBody := "#!/bin/sh\nprintf 'pwd=%s\\nmarker=%s\\nasset=%s\\nskill_dir=%s\\n' \"$PWD\" \"$(cat marker.txt)\" \"$(cat \"$1\")\" \"$SATELLE_SKILL_DIR\"\n"
	if err := os.WriteFile(filepath.Join(skillRoot, "scripts", "check.sh"), []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillRoot, "assets", "rule.txt"), []byte("from-asset\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wantWorktree := worktree
	if resolved, err := filepath.EvalSymlinks(worktree); err == nil {
		wantWorktree = resolved
	}
	wantSkillDir := skillRoot
	if resolved, err := filepath.EvalSymlinks(skillRoot); err == nil {
		wantSkillDir = resolved
	}

	for _, tc := range []struct {
		name   string
		script string
	}{
		{"via sh", "sh scripts/check.sh assets/rule.txt\n"},
		{"executable", "scripts/check.sh assets/rule.txt\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"dircheck"}}}, map[string]workflow.Gate{
				"dircheck": {Skill: "dircheck"},
			})
			r.Dir = worktree
			r.Skills["dircheck"] = workflow.Skill{
				Name:   "dircheck",
				Path:   filepath.Join(wantSkillDir, workflow.SkillFile),
				Dir:    wantSkillDir,
				Meta:   map[string]string{workflow.KeyType: workflow.TypeCheck},
				Script: tc.script,
			}
			in, err := r.Input("dircheck")
			if err != nil || in.Check == nil {
				t.Fatalf("Input: %+v %v", in, err)
			}
			if !strings.Contains(strings.Join(in.Check.Env, "\n"), "SATELLE_SKILL_DIR="+wantSkillDir) || !strings.Contains(in.Check.Stdin, `"skill_dir":`) {
				t.Errorf("Input lacks skill dir: env=%v stdin=%s", in.Check.Env, in.Check.Stdin)
			}
			rs, pass := r.Execute(context.Background())
			if !pass || len(rs) != 1 || rs[0].Result != Accept {
				t.Fatalf("Execute: pass=%v rs=%+v", pass, rs)
			}
			for _, want := range []string{
				"pwd=" + wantWorktree,
				"marker=from-worktree",
				"asset=from-asset",
				"skill_dir=" + wantSkillDir,
			} {
				if !strings.Contains(rs[0].Notes, want) {
					t.Errorf("notes lack %q:\n%s", want, rs[0].Notes)
				}
			}
		})
	}
}

type credFixture struct {
	base, url, wt                           string
	userMarker, evil, evil2, ask, gitconfig string
	authorised                              *atomic.Bool
}

func newCredFixture(t *testing.T) *credFixture {
	t.Helper()
	backend := filepath.Join(gittest.Git(t, t.TempDir(), "--exec-path"), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend is not installed")
	}
	work, root := t.TempDir(), t.TempDir()
	gittest.Git(t, work, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "README"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, work, "add", "README")
	gittest.Git(t, work, "commit", "-q", "-m", "one")
	gittest.Git(t, root, "clone", "-q", "--bare", work, filepath.Join(root, "r.git"))
	f := &credFixture{authorised: new(atomic.Bool)}
	cgiH := &cgi.Handler{Path: backend, Env: append([]string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}, gittest.Env()...), InheritEnv: []string{"PATH", "HOME"}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "u" || p != "p" {
			w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
			http.Error(w, "unauthorised", http.StatusUnauthorized)
			return
		}
		f.authorised.Store(true)
		cgiH.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	f.base, f.url = srv.URL, srv.URL+"/r.git"
	marks := t.TempDir()
	f.userMarker, f.evil, f.evil2, f.ask = filepath.Join(marks, "user"), filepath.Join(marks, "evil"), filepath.Join(marks, "evil2"), filepath.Join(marks, "ask")
	askScript := filepath.Join(t.TempDir(), "ask")
	if err := os.WriteFile(askScript, []byte("#!/bin/sh\ntouch '"+f.ask+"'\necho p\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f.gitconfig = filepath.Join(home, ".gitconfig")
	f.writeGlobal(t, "[http]\n\tsslCAInfo = "+ca+"\n")
	f.wt = t.TempDir()
	gittest.Git(t, f.wt, "init", "-q")
	for _, kv := range [][2]string{
		{"remote.origin.url", f.url},
		{"credential.helper", "!touch '" + f.evil + "'"},
		{"credential." + f.base + ".helper", "!touch '" + f.evil2 + "'"},
		{"core.askPass", askScript},
	} {
		gittest.Git(t, f.wt, "config", kv[0], kv[1])
	}
	return f
}

func (f *credFixture) writeGlobal(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(f.gitconfig, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *credFixture) addUserHelper(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(f.gitconfig)
	if err != nil {
		t.Fatal(err)
	}
	f.writeGlobal(t, string(b)+"[credential \""+f.base+"\"]\n\thelper = \"!f(){ touch '"+f.userMarker+"'; echo username=u; echo password=p; }; f\"\n")
}

func (f *credFixture) commitSubmodule(t *testing.T, extra string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.wt, ".gitmodules"), []byte("[submodule \"sub\"]\n\tpath = sub\n\turl = "+f.url+"\n"+extra), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, f.wt, "add", ".gitmodules")
	gittest.Git(t, f.wt, "commit", "-q", "-m", "modules")
	gittest.Git(t, f.wt, "update-index", "--add", "--cacheinfo", "160000,"+gittest.Git(t, f.wt, "rev-parse", "HEAD")+",sub")
	gittest.Git(t, f.wt, "commit", "-q", "-m", "sub")
}

func (f *credFixture) fetch(t *testing.T) (int, string) {
	t.Helper()
	code, notes, err := RunCheckCode(context.Background(), "git fetch -q origin", f.wt, CheckEnv{Worktree: f.wt, Control: t.TempDir()}, time.Minute)
	if err != nil {
		t.Fatalf("part check: %v\n%s", err, notes)
	}
	return code, notes
}

func (f *credFixture) noCheckoutProgramRan(t *testing.T) {
	t.Helper()
	for _, m := range []string{f.evil, f.evil2, f.ask} {
		if _, err := os.Stat(m); err == nil {
			t.Errorf("the checkout's own credential program ran: %s exists", m)
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestPartCheckKeepsUserCredentialHelper(t *testing.T) {
	f := newCredFixture(t)
	f.addUserHelper(t)
	code, notes := f.fetch(t)
	if code != 0 || !exists(f.userMarker) || !f.authorised.Load() {
		t.Fatalf("fetch exit %d, user helper ran %v, authorised %v; notes:\n%s", code, exists(f.userMarker), f.authorised.Load(), notes)
	}
	if strings.Contains(notes, "kept no git credential helper") {
		t.Errorf("helpers were withheld: %s", notes)
	}
	f.noCheckoutProgramRan(t)
}

func TestPartCheckWithholdsUserHelperWhenCheckoutSteersTransport(t *testing.T) {
	setKey := func(key, value string) func(*testing.T, *credFixture) {
		return func(t *testing.T, f *credFixture) {
			gittest.Git(t, f.wt, "config", key, strings.ReplaceAll(value, "<url>", strings.TrimPrefix(f.url, "https://")))
		}
	}
	for _, c := range []struct {
		name  string
		setup func(*testing.T, *credFixture)
		want  string
		leak  string
	}{
		{"TLS with userinfo", setKey("http.https://u:sekrit@127.0.0.1.sslVerify", "false"), "http.*.sslverify", "sekrit"},
		{"bare http rewrite base", setKey("url.http://.insteadOf", "https://"), "url.*.insteadof", ""},
		{"remote-helper pushurl", setKey("remote.origin.pushurl", "https::http://<url>"), "remote.*.pushurl", "127.0.0.1"},
		{"inactive include", setKey("includeIf.onbranch:never.path", filepath.Join(os.TempDir(), "satelle-no-such-include")), "includeif.*.path", ""},
		{"submodule gitdir", func(t *testing.T, f *credFixture) {
			sub := filepath.Join(f.wt, ".git", "modules", "x")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sub, "config"), []byte("[http]\n\tsslVerify = false\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "submodules", ""},
		{"embedded submodule git dir", func(t *testing.T, f *credFixture) {
			sub := filepath.Join(f.wt, "sub")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, sub, "init", "-q")
			gittest.Git(t, sub, "config", "http.sslVerify", "false")
			f.commitSubmodule(t, "")
		}, "submodules", ""},
		{"submodule gitfile elsewhere", func(t *testing.T, f *credFixture) {
			gittest.Git(t, f.wt, "init", "-q", "--separate-git-dir="+filepath.Join(t.TempDir(), "sub.git"), "sub")
			gittest.Git(t, filepath.Join(f.wt, "sub"), "config", "http.sslVerify", "false")
			f.commitSubmodule(t, "")
		}, "submodules", ""},
		{"committed fetchRecurseSubmodules", func(t *testing.T, f *credFixture) {
			f.commitSubmodule(t, "\tfetchRecurseSubmodules = true\n")
		}, "submodules", ""},
		{"local submodule key", setKey("submodule.x.url", "https://<url>"), "submodules", "127.0.0.1"},
		{"gitmodules removed but committed", func(t *testing.T, f *credFixture) {
			sub := filepath.Join(f.wt, "sub")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, sub, "init", "-q")
			gittest.Git(t, sub, "config", "http.sslVerify", "false")
			f.commitSubmodule(t, "\tfetchRecurseSubmodules = true\n")
			gittest.Git(t, f.wt, "rm", "-q", ".gitmodules")
		}, "submodules", ""},
		{"gitlink in HEAD only", func(t *testing.T, f *credFixture) {
			gittest.Git(t, f.wt, "commit", "-q", "--allow-empty", "-m", "base")
			gittest.Git(t, f.wt, "update-index", "--add", "--cacheinfo", "160000,"+gittest.Git(t, f.wt, "rev-parse", "HEAD")+",sub")
			gittest.Git(t, f.wt, "commit", "-q", "-m", "sub")
			gittest.Git(t, f.wt, "rm", "-q", "--cached", "sub")
		}, "submodules", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCredFixture(t)
			f.addUserHelper(t)
			c.setup(t, f)
			code, notes := f.fetch(t)
			note, _, _ := strings.Cut(notes, "\n")
			if code == 0 || exists(f.userMarker) || f.authorised.Load() {
				t.Fatalf("fetch exit %d, user helper ran %v, authorised %v; notes:\n%s", code, exists(f.userMarker), f.authorised.Load(), notes)
			}
			if !strings.Contains(note, "kept no git credential helper") || !strings.Contains(note, "remove them from the checkout") || !strings.Contains(note, c.want) || strings.Contains(note, "global git config") {
				t.Errorf("note %q does not name %q with the remove wording", note, c.want)
			}
			for _, leak := range []string{c.leak, "u:"} {
				if leak != "" && strings.Contains(note, leak) {
					t.Errorf("note %q carries %q", note, leak)
				}
			}
			f.noCheckoutProgramRan(t)
		})
	}
}

func (f *credFixture) addUnscopedUserHelper(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(f.gitconfig)
	if err != nil {
		t.Fatal(err)
	}
	f.writeGlobal(t, string(b)+"[credential]\n\thelper = \"!f(){ touch '"+f.userMarker+"'; echo username=u; echo password=p; }; f\"\n")
}

func bareRepoOnDisk(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	gittest.Git(t, work, "init", "-q")
	gittest.Git(t, work, "commit", "-q", "--allow-empty", "-m", "one")
	bare := filepath.Join(t.TempDir(), "d.git")
	gittest.Git(t, work, "clone", "-q", "--bare", work, bare)
	return bare
}

func TestPartCheckKeptHelpersNeverReachClearTextSubmodule(t *testing.T) {
	var requests atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
		http.Error(w, "unauthorised", http.StatusUnauthorized)
	}))
	t.Cleanup(plain.Close)
	bare := bareRepoOnDisk(t)
	for _, c := range []struct{ name, url, refusal string }{
		{"http", plain.URL + "/r.git", ""},
		{"https::http", "https::" + plain.URL + "/r.git", ""},
		{"local path", bare, "transport 'file' not allowed"},
		{"file url", "file://" + bare, "transport 'file' not allowed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			requests.Store(0)
			f := newCredFixture(t)
			f.addUserHelper(t)
			f.addUnscopedUserHelper(t)
			gittest.Git(t, f.wt, "commit", "-q", "--allow-empty", "-m", "base")
			home := gittest.Git(t, f.wt, "rev-parse", "--abbrev-ref", "HEAD")
			gittest.Git(t, f.wt, "checkout", "-q", "-b", "withsub")
			if err := os.WriteFile(filepath.Join(f.wt, ".gitmodules"), []byte("[submodule \"sub\"]\n\tpath = sub\n\turl = "+c.url+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, f.wt, "add", ".gitmodules")
			gittest.Git(t, f.wt, "update-index", "--add", "--cacheinfo", "160000,"+gittest.Git(t, f.wt, "rev-parse", "HEAD")+",sub")
			gittest.Git(t, f.wt, "commit", "-q", "-m", "sub")
			gittest.Git(t, f.wt, "checkout", "-q", home)
			code, notes, err := RunCheckCode(context.Background(), "git checkout -q withsub && git submodule update --init", f.wt, CheckEnv{Worktree: f.wt, Control: t.TempDir()}, time.Minute)
			if err != nil {
				t.Fatalf("part check: %v\n%s", err, notes)
			}
			if code == 0 || exists(f.userMarker) || requests.Load() != 0 {
				t.Fatalf("submodule update exit %d, user helper ran %v, clear-text requests %d; notes:\n%s", code, exists(f.userMarker), requests.Load(), notes)
			}
			if strings.Contains(notes, "kept no git credential helper") {
				t.Errorf("helpers were withheld, so the pins were not exercised: %s", notes)
			}
			if c.refusal != "" && !strings.Contains(notes, c.refusal) {
				t.Errorf("notes do not carry git's %q refusal:\n%s", c.refusal, notes)
			}
			f.noCheckoutProgramRan(t)
		})
	}
}

func TestPartCheckKeptHelperFetchesUserNamedFile(t *testing.T) {
	f := newCredFixture(t)
	f.addUserHelper(t)
	code, notes, err := RunCheckCode(context.Background(), "git fetch -q file://"+bareRepoOnDisk(t), f.wt, CheckEnv{Worktree: f.wt, Control: t.TempDir()}, time.Minute)
	if err != nil || code != 0 {
		t.Fatalf("a file:// fetch the check names: exit %d, %v; notes:\n%s", code, err, notes)
	}
	if strings.Contains(notes, "kept no git credential helper") {
		t.Errorf("helpers were withheld, so the pin was not exercised: %s", notes)
	}
}

func TestPartCheckKeptHelperRefusesOtherTransports(t *testing.T) {
	f := newCredFixture(t)
	f.addUnscopedUserHelper(t)
	for _, url := range []string{"ftp://", "ftps://", "git://"} {
		t.Run(url, func(t *testing.T) {
			gittest.Git(t, f.wt, "config", "remote.origin.url", url+strings.TrimPrefix(f.url, "https://"))
			code, notes := f.fetch(t)
			if code == 0 || exists(f.userMarker) || !strings.Contains(notes, "not allowed") {
				t.Fatalf("fetch exit %d, user helper ran %v; want the transport refused; notes:\n%s", code, exists(f.userMarker), notes)
			}
			if strings.Contains(notes, "kept no git credential helper") {
				t.Errorf("helpers were withheld, so the pin was not exercised: %s", notes)
			}
			f.noCheckoutProgramRan(t)
		})
	}
}

func TestPartCheckNoUserHelperRunsNone(t *testing.T) {
	probe := gittest.Command(t, t.TempDir(), "config", "--system", "--get-regexp", `^credential\..*helper$`)
	probe.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	if out, _ := probe.Output(); len(bytes.TrimSpace(out)) > 0 {
		t.Skip("the host's system git config sets a credential helper, so no system helper cannot be arranged")
	}
	f := newCredFixture(t)
	code, notes := f.fetch(t)
	if code == 0 || f.authorised.Load() {
		t.Fatalf("fetch exit %d, authorised %v; notes:\n%s", code, f.authorised.Load(), notes)
	}
	f.noCheckoutProgramRan(t)
	code, notes, err := RunCheckCode(context.Background(), effectiveHelpers, f.wt, CheckEnv{Worktree: f.wt, Control: t.TempDir()}, time.Minute)
	if err != nil || code != 0 || notes != "" {
		t.Fatalf("credential helpers in the part check: exit %d, %q, %v; want none after the reset", code, notes, err)
	}
}
