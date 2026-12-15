//go:build linux

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/syncstate"
)

type doctorFixture struct {
	dir, home, bin string
	timerState     string
	running        buildinfo.Info
}

var doctorBuild = buildinfo.Info{Name: "satelled", Version: "1.0.0", Commit: "aaaaaaaaaaaa", BuildTime: "2026-11-09T00:00:00Z"}

const fixtureDoctorChecks = "[[check]]\nskill = \"fixture-check\"\nfix = \"fix what it names\"\n\n[[items]]\nname = \"drift\"\nkind = \"story\"\ntag = \"drift\"\nfix = \"satelle story get {id}\"\n"

func newDoctorFixture(t *testing.T) *doctorFixture {
	t.Helper()
	f := &doctorFixture{dir: isolate(t), home: os.Getenv("HOME"), bin: t.TempDir(), running: doctorBuild}
	f.timerState = filepath.Join(f.bin, "timer-state")
	writeFile(t, f.timerState, "active\n")
	writeExec(t, filepath.Join(f.bin, "systemctl"), "#!/bin/sh\ncase \"$*\" in *is-active*) cat "+f.timerState+";; esac\n")
	satelled := filepath.Join(f.bin, "satelled")
	writeExec(t, satelled, "#!/bin/sh\necho '"+doctorBuild.String()+"'\n")
	writeExec(t, filepath.Join(f.bin, "satelle"), "cli")
	if err := buildinfo.Record(config.GlobalDir(), filepath.Join(f.bin, "satelle"), "satelle 1.0.0 (commit bbbbbbbbbbbb, built t)"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", f.bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(struct {
			Status string `json:"status"`
			buildinfo.Info
		}{"ok", f.running})
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	writeFile(t, filepath.Join(config.GlobalDir(), config.GlobalConfigName), fmt.Sprintf("[service]\nport = %d\n", port))
	units := filepath.Join(f.home, ".config", "systemd", "user")
	writeFile(t, filepath.Join(units, serviceUnitName), renderUnit(satelled, "127.0.0.1", port))
	writeFile(t, filepath.Join(units, syncTimerName), renderSyncTimer())

	must(t, "init", "--hooks=claude")
	writeFile(t, filepath.Join(f.dir, ".satelle", "skills", "fixture-check.md"), "---\nname: fixture-check\ntype: check\n---\n\n```sh\n[ -f FAIL ] && { cat FAIL; exit 1; }\nexit 0\n```\n")
	doctorToml := filepath.Join(f.dir, ".satelle", "doctor.toml")
	shipped, err := os.ReadFile(doctorToml)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, doctorToml, string(shipped)+"\n"+fixtureDoctorChecks)
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	if err := syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), syncstate.Pass{Store: "satelle.dev project p", Pushed: 2, Pulled: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return f
}

func digest(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, root := range roots {
		m[root] = "absent"
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if d.IsDir() {
				m[p] = "dir"
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			sum := sha256.Sum256(b)
			m[p] = hex.EncodeToString(sum[:]) + " " + info.Mode().String()
			return nil
		})
	}
	return m
}

func sameDigest(a, b map[string]string) []string {
	var diff []string
	for k, v := range a {
		if b[k] != v {
			diff = append(diff, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			diff = append(diff, k+" (new)")
		}
	}
	slices.Sort(diff)
	return diff
}

func doctorJSON(t *testing.T) (doctorReport, string, error) {
	t.Helper()
	text, _ := run(t, "", "doctor")
	out, err := run(t, "", "doctor", "--json")
	var rep doctorReport
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil {
		t.Fatalf("doctor --json: %v\n%s", jerr, out)
	}
	return rep, text, err
}

func TestDoctorReportsEachIssueAndChangesNothing(t *testing.T) {
	type want struct{ check, problem, fix string }
	cases := []struct {
		name  string
		setup func(t *testing.T, f *doctorFixture)
		want  []want
		note  string
		not   string
	}{
		{name: "clean"},
		{name: "invalid config", setup: func(t *testing.T, f *doctorFixture) {
			p := filepath.Join(f.dir, ".satelle", "satelle.toml")
			b, _ := os.ReadFile(p)
			writeFile(t, p, string(b)+"\n[gate]\nbogus_key = 1\n")
		}, want: []want{{"config", "bogus_key", "satelle validate"}}},
		{name: "substrate drift", setup: func(t *testing.T, f *doctorFixture) {
			writeFile(t, filepath.Join(f.dir, ".satelle", "skills", "stale.md"), "---\nname: stale\ntype: skill\ndescription: Names a removed command.\n---\n\nRun `satelle story docs <id>`.\n")
		}, want: []want{{"substrate", ".satelle/skills/stale.md:7: command: satelle story docs", "satelle help"}}},
		{name: "volatile literal", setup: func(t *testing.T, f *doctorFixture) {
			writeFile(t, filepath.Join(f.dir, ".satelle", "skills", "stale.md"), "---\nname: stale\ntype: skill\ndescription: Names a release.\n---\n\nUses v1.0.57 of the binary.\n")
		}, want: []want{{"volatile", ".satelle/skills/stale.md:7: volatile: version", "volatile.toml"}}},
		{name: "init would add", setup: func(t *testing.T, f *doctorFixture) {
			if err := os.Remove(filepath.Join(f.dir, ".satelle", "agents.toml")); err != nil {
				t.Fatal(err)
			}
		}, want: []want{{"init", initProblem("agents.toml"), "satelle init --print .satelle/agents.toml"}}},
		{name: "running differs", setup: func(t *testing.T, f *doctorFixture) {
			f.running.Version = "0.9.0"
		}, want: []want{{"versions", "differs from the installed one", "satelle service restart"}}},
		{name: "CLI differs", setup: func(t *testing.T, f *doctorFixture) {
			if err := buildinfo.Record(config.GlobalDir(), filepath.Join(f.bin, "satelle"), "satelle 1.0.1 (commit bbbbbbbbbbbb, built t)"); err != nil {
				t.Fatal(err)
			}
		}, want: []want{{"versions", "satelle 1.0.1 differs from satelled 1.0.0", "satelle update"}}},
		{name: "timer missing", setup: func(t *testing.T, f *doctorFixture) {
			if err := os.Remove(filepath.Join(f.home, ".config", "systemd", "user", syncTimerName)); err != nil {
				t.Fatal(err)
			}
		}, want: []want{{"sync", "is not installed", "satelle service install"}}},
		{name: "timer inactive", setup: func(t *testing.T, f *doctorFixture) {
			writeFile(t, f.timerState, "inactive\n")
		}, want: []want{{"sync", syncTimerName + " is inactive", "satelle service install"}}},
		{name: "failed pass", setup: func(t *testing.T, f *doctorFixture) {
			r, _ := findRepo("")
			_ = syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), syncstate.Pass{Store: "satelle.dev project p", Reason: "1 item(s) not synced: sto_x (diverged)", Pushed: 3, Forked: []string{"sto_x (diverged)"}}, time.Now())
		}, want: []want{{"sync", "the last sync pass failed", "satelle ledger status"}}, note: "pushed 3 item(s), pulled 0 item(s), forked 1: sto_x (diverged)", not: "not pulled again"},
		{name: "held fork", setup: func(t *testing.T, f *doctorFixture) {
			r, _ := findRepo("")
			_ = syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), syncstate.Pass{Store: "satelle.dev project p", Reason: "1 item(s) not synced: sto_x (diverged at 2)",
				Forked: []string{"sto_x (diverged at 2)"},
				Forks:  []syncstate.Fork{{Item: "sto_x", Local: "a", Store: "b", State: "diverged at 2", Seq: 2, Pulled: true, Skipped: 3}}}, time.Now())
		}, want: []want{{"sync", "the last sync pass failed", "satelle ledger status"}}, note: "forked 1: sto_x (diverged at 2); not pulled again while neither head changed: sto_x (3 pass(es))"},
		{name: "seats", setup: func(t *testing.T, f *doctorFixture) {
			done := createID(t, "story", "create", "--title", "finished", "--criteria", "c")
			must(t, "story", "set", done, "--status", "done")
			machine, host := thisMachine(t)
			staleSeat(t, done, "s-done", machine, host)
			gone := createID(t, "story", "create", "--title", "elsewhere", "--criteria", "c")
			wt := filepath.Join(t.TempDir(), "wt")
			gittest.Git(t, f.dir, "add", "-A")
			gittest.Git(t, f.dir, "commit", "-q", "-m", "fixture")
			gittest.Git(t, f.dir, "worktree", "add", "-q", wt)
			t.Chdir(wt)
			must(t, "story", "seat", gone, "--session", "s-gone")
			t.Chdir(f.dir)
			if err := os.RemoveAll(wt); err != nil {
				t.Fatal(err)
			}
			declaredFixture(t, f.dir)
		}, want: []want{
			{"seats", "a terminal state", "--session s-done"},
			{"seats", "no longer exists", "--session s-gone"},
		}},
		{name: "moved", setup: func(t *testing.T, f *doctorFixture) {
			id := createID(t, "story", "create", "--title", "migrated", "--criteria", "c")
			appendMovedAndPlaced(t, id, "nowhere")
			writeFile(t, filepath.Join(f.dir, "want-id"), id)
		}, want: []want{{"moved", "\"nowhere\"", "satelle story set {id} --status"}}},
		{name: "configured check", setup: func(t *testing.T, f *doctorFixture) {
			writeFile(t, filepath.Join(f.dir, "FAIL"), "skills/x.md:1: command: satelle nope\n")
		}, want: []want{{"check:fixture-check", "satelle nope", "fix what it names"}}},
		{name: "context over the limit", setup: func(t *testing.T, f *doctorFixture) {
			f.limit(t, hook.Claude, 1)
		}, want: []want{{checkContextName, "claude: the session-start context is", kernel.HarnessFile}}},
		{name: "open items", setup: func(t *testing.T, f *doctorFixture) {
			id := createID(t, "story", "create", "--title", "a drift", "--criteria", "c", "--tag", "drift")
			writeFile(t, filepath.Join(f.dir, "want-id"), id)
		}, want: []want{{"open:drift", "a drift", "satelle story get {id}"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDoctorFixture(t)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			r, _ := findRepo("")
			before := digest(t, f.dir, os.Getenv("SATELLE_HOME"), r.Runtime)
			rep, text, err := doctorJSON(t)
			if d := sameDigest(before, digest(t, f.dir, os.Getenv("SATELLE_HOME"), r.Runtime)); len(d) != 0 {
				t.Fatalf("doctor wrote: %v", d)
			}
			if len(tc.want) == 0 {
				if err != nil || len(rep.Issues) != 0 || !strings.Contains(text, "no issues") {
					t.Fatalf("clean fixture: err %v, issues %+v\n%s", err, rep.Issues, text)
				}
				return
			}
			if ExitCodeOf(err) != 1 {
				t.Errorf("exit %d, want 1 (%v)", ExitCodeOf(err), err)
			}
			for _, w := range tc.want {
				fix := w.fix
				if strings.Contains(fix, "{id}") {
					id, _ := os.ReadFile(filepath.Join(f.dir, "want-id"))
					fix = strings.ReplaceAll(fix, "{id}", string(id))
				}
				found := false
				for _, is := range rep.Issues {
					if is.Check == w.check && strings.Contains(is.Problem, w.problem) && strings.Contains(is.Fix, fix) {
						found = true
					}
				}
				if !found {
					t.Errorf("no %s issue with %q and fix %q in %+v", w.check, w.problem, fix, rep.Issues)
				}
				if !strings.Contains(text, w.check+": ") || !strings.Contains(text, "  fix: ") {
					t.Errorf("text output lacks the %s issue and its fix:\n%s", w.check, text)
				}
			}
			for _, is := range rep.Issues {
				if !slices.ContainsFunc(tc.want, func(w want) bool { return w.check == is.Check }) {
					t.Errorf("unexpected issue %+v", is)
				}
			}
			if tc.note != "" && !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, tc.note) }) {
				t.Errorf("no note with %q in %v", tc.note, rep.Notes)
			}
			if tc.not != "" && slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, tc.not) }) {
				t.Errorf("a note has %q: %v", tc.not, rep.Notes)
			}
		})
	}
}

func TestDoctorCreatesNoRuntime(t *testing.T) {
	isolate(t)
	must(t, "init")
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.Runtime); err == nil {
		t.Skip("init created the runtime")
	}
	_, _ = run(t, "", "doctor")
	if _, err := os.Stat(r.Runtime); !os.IsNotExist(err) {
		t.Fatalf("doctor created the runtime %s: %v", r.Runtime, err)
	}
}

func hookContextText(t *testing.T, dir string) (ctx, msg, raw string) {
	t.Helper()
	out, err := run(t, fmt.Sprintf(`{"session_id":"s-hook","cwd":%q}`, dir), "hook", "context")
	if err != nil {
		t.Fatalf("hook context: %v\n%s", err, out)
	}
	var env struct {
		Hook struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
		Message string `json:"systemMessage"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("hook output: %v\n%s", err, out)
	}
	return env.Hook.Context, env.Message, out
}

func TestHookContextRunsTheDoctorChecks(t *testing.T) {
	f := newDoctorFixture(t)
	if err := os.Remove(filepath.Join(f.dir, ".satelle", "agents.toml")); err != nil {
		t.Fatal(err)
	}
	createID(t, "story", "create", "--title", "a drift", "--criteria", "c", "--tag", "drift")
	writeFile(t, filepath.Join(f.dir, "FAIL"), "one\ntwo\n")
	rep, _, _ := doctorJSON(t)
	ctx, msg, _ := hookContextText(t, f.dir)
	if !strings.Contains(ctx, fmt.Sprintf("satelle doctor: %d issue(s)", len(rep.Issues))) {
		t.Fatalf("no doctor block for %d issues:\n%s", len(rep.Issues), ctx)
	}
	counts := map[string]int{}
	first := map[string]string{}
	for _, is := range rep.Issues {
		if counts[is.Check] == 0 {
			first[is.Check] = is.Fix
		}
		counts[is.Check]++
	}
	for c, n := range counts {
		if !strings.Contains(ctx, fmt.Sprintf("  %s (%d): ", c, n)) || !strings.Contains(ctx, "fix: "+first[c]) {
			t.Errorf("the block lacks %s (%d) with fix %q:\n%s", c, n, first[c], ctx)
		}
	}
	if !strings.Contains(ctx, "  check:fixture-check (2): one — fix: fix what it names\n") {
		t.Errorf("the block lacks the fixture check's problem and fix:\n%s", ctx)
	}
	if !strings.HasPrefix(msg, fmt.Sprintf("satelle doctor: %d issue(s)", len(rep.Issues))) {
		t.Fatalf("no systemMessage for %d issues:\n%s", len(rep.Issues), msg)
	}
	for c, n := range counts {
		if !strings.Contains(msg, fmt.Sprintf("  %s (%d)", c, n)) || (first[c] != "" && !strings.Contains(msg, "fix: "+first[c])) {
			t.Errorf("the systemMessage lacks %s (%d) with fix %q:\n%s", c, n, first[c], msg)
		}
	}
	if !strings.Contains(msg, "  check:fixture-check (2) — fix: fix what it names\n") || strings.Contains(msg, ": one") {
		t.Errorf("the systemMessage is not the fixture check's count and fix alone:\n%s", msg)
	}
	clean := newDoctorFixture(t)
	if ctx, _, raw := hookContextText(t, clean.dir); strings.Contains(ctx, "satelle doctor:") || strings.Contains(ctx, "not checked") || strings.Contains(raw, "systemMessage") {
		t.Errorf("a clean repo printed a doctor block or a systemMessage:\n%s", raw)
	}
}

func TestHookContextDoctorBudget(t *testing.T) {
	f := newDoctorFixture(t)
	marks := t.TempDir()
	started, release := filepath.Join(marks, "started"), filepath.Join(marks, "release")
	script := fmt.Sprintf("touch '%s'; until [ -e '%s' ]; do sleep 0.05; done; exit 0", started, release)
	writeFile(t, filepath.Join(f.dir, ".satelle", "skills", "fixture-check.md"), "---\nname: fixture-check\ntype: check\n---\n\n```sh\n"+script+"\n```\n")
	budget, cut := context.WithCancel(context.Background())
	prev := sessionDoctorContext
	sessionDoctorContext = func() (context.Context, context.CancelFunc) { return budget, cut }
	t.Cleanup(func() {
		sessionDoctorContext = prev
		_ = os.WriteFile(release, nil, 0o644)
		cut()
	})
	type hookResult struct {
		out string
		err error
	}
	done := make(chan hookResult, 1)
	go func() {
		out, err := run(t, fmt.Sprintf(`{"session_id":"s-hook","cwd":%q}`, f.dir), "hook", "context")
		done <- hookResult{out, err}
	}()
	waited := make(chan struct{})
	go func() {
		for {
			if _, err := os.Stat(started); err == nil && onlyConfiguredChecksRun() {
				cut()
				return
			}
			select {
			case <-waited:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	ceiling := time.Minute
	if dl, ok := t.Deadline(); ok {
		ceiling = time.Until(dl) - 10*time.Second
	}
	var res hookResult
	select {
	case res = <-done:
		close(waited)
	case <-time.After(ceiling):
		close(waited)
		_, serr := os.Stat(started)
		_ = os.WriteFile(release, nil, 0o644)
		cut()
		<-done
		t.Fatalf("hook context did not return while check:fixture-check was still running past its cut budget (started=%v)", serr == nil)
	}
	if _, err := os.Stat(release); err == nil {
		t.Fatal("hook context returned only after check:fixture-check was released")
	}
	if res.err != nil {
		t.Fatalf("hook context: %v\n%s", res.err, res.out)
	}
	var env struct {
		Hook struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(res.out), &env); err != nil {
		t.Fatalf("hook output: %v\n%s", err, res.out)
	}
	ctx, raw := env.Hook.Context, res.out
	const cutLine = "  not checked within 2s at session start: "
	var unchecked []string
	for _, line := range strings.Split(ctx, "\n") {
		if rest, ok := strings.CutPrefix(line, cutLine); ok {
			names, _, _ := strings.Cut(rest, "; ")
			unchecked = strings.Split(names, ", ")
		}
	}
	if !slices.Contains(unchecked, "check:fixture-check") {
		t.Fatalf("the cut check is not named:\n%s", ctx)
	}
	if strings.Contains(raw, "systemMessage") {
		t.Errorf("a cut check with no issues gave a systemMessage:\n%s", raw)
	}
}

func onlyConfiguredChecksRun() bool {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "internal/cli.runDoctor.func1(") && !strings.Contains(g, "internal/cli.runConfiguredCheck(") {
			return false
		}
	}
	return true
}

func TestUpdateClearsTheSyncIssue(t *testing.T) {
	f := newDoctorFixture(t)
	timer := filepath.Join(f.home, ".config", "systemd", "user", syncTimerName)
	if err := os.Remove(timer); err != nil {
		t.Fatal(err)
	}
	rep, text, _ := doctorJSON(t)
	if !slices.ContainsFunc(rep.Issues, func(i doctorIssue) bool {
		return i.Check == "sync" && strings.Contains(i.Problem, "is not installed")
	}) {
		t.Fatalf("before update doctor does not report the missing timer:\n%s", text)
	}
	t.Setenv(envNoService, "")
	prev := updateTarget
	updateTarget = func() (string, error) { return filepath.Join(f.bin, "satelle"), nil }
	t.Cleanup(func() { updateTarget = prev })
	releaseServer(t, "v"+buildinfo.Version, []string{"serve-v" + doctorBuild.Version}, nil, "")
	if out, err := run(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s", err, out)
	}
	for _, p := range []string{timer, filepath.Join(f.home, ".config", "systemd", "user", syncServiceName)} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("update did not install %s: %v", p, err)
		}
	}
	rep, text, _ = doctorJSON(t)
	for _, i := range rep.Issues {
		if i.Check == "sync" {
			t.Errorf("after update doctor still reports a sync issue: %+v\n%s", i, text)
		}
	}
}

func TestDoctorNamesPreV1Repos(t *testing.T) {
	f := newDoctorFixture(t)
	oldA, _ := newPreV1Repo(t)
	oldB, mB := newPreV1Repo(t)
	registerProjects(t, f.dir, oldA, oldB)
	noDump := func(t *testing.T, rep doctorReport) {
		t.Helper()
		for _, is := range rep.Issues {
			if strings.Contains(is.Problem, "unknown key") || strings.Contains(is.Problem, "sync pass failed") {
				t.Errorf("issue dumps the configuration: %+v", is)
			}
		}
		for _, n := range rep.Notes {
			if strings.Contains(n, "unknown key") {
				t.Errorf("note dumps the configuration: %s", n)
			}
		}
	}

	rep, _, err := doctorJSON(t)
	if err != nil {
		t.Fatalf("a clean v1 repo with pre-1.0 neighbours failed doctor: %v %+v", err, rep)
	}
	var notes []string
	for _, n := range rep.Notes {
		if strings.HasPrefix(n, "upgrade: ") {
			notes = append(notes, n)
		}
	}
	if len(notes) != 2 {
		t.Fatalf("want two upgrade notes, got %q", rep.Notes)
	}
	for i, p := range []string{oldA, oldB} {
		if !strings.HasPrefix(notes[i], "upgrade: "+p+": needs upgrade") || !strings.Contains(notes[i], "satelle upgrade --archive") {
			t.Errorf("note %d = %q, want %s needing upgrade", i, notes[i], p)
		}
	}
	for _, is := range rep.Issues {
		if is.Check == "upgrade" {
			t.Errorf("a v1 repo raised an upgrade issue: %+v", is)
		}
	}
	noDump(t, rep)

	t.Chdir(oldB)
	rep, text, err := doctorJSON(t)
	if err == nil || ExitCodeOf(err) != ExitError {
		t.Fatalf("doctor in a pre-1.0 repo: want exit 1, got %v", err)
	}
	if len(rep.Issues) != 1 || rep.Issues[0].Check != "upgrade" || rep.Issues[0].Fix != "satelle upgrade --archive" ||
		rep.Issues[0].Problem != needsUpgradeLine(oldB, mB) {
		t.Fatalf("issues %+v, want the one upgrade issue", rep.Issues)
	}
	for _, n := range rep.Notes {
		if strings.Contains(n, oldB) {
			t.Errorf("the repo doctor runs in is also a note: %s", n)
		}
	}
	noDump(t, rep)
	if strings.Contains(text, "unknown key") || !strings.Contains(text, "fix: satelle upgrade --archive") {
		t.Errorf("doctor text:\n%s", text)
	}

	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	before := digest(t, oldB, os.Getenv("SATELLE_HOME"), r.Runtime)
	out, err := run(t, "", "doctor", "--resolve", "--json")
	if err == nil {
		t.Fatalf("--resolve left nothing:\n%s", out)
	}
	var res resolveReport
	if jerr := json.Unmarshal([]byte(out), &res); jerr != nil {
		t.Fatalf("doctor --resolve --json: %v\n%s", jerr, out)
	}
	if len(res.Actions) != 0 || len(res.Left) != 1 || res.Left[0].Check != "upgrade" || res.Left[0].Fix != "satelle upgrade --archive" {
		t.Errorf("--resolve = %+v, want the upgrade issue left and no action", res)
	}
	if d := sameDigest(before, digest(t, oldB, os.Getenv("SATELLE_HOME"), r.Runtime)); len(d) != 0 {
		t.Errorf("--resolve in a pre-1.0 repo changed %v", d)
	}
}

func TestHookContextInAPreV1RepoIsOneLine(t *testing.T) {
	f := newDoctorFixture(t)
	dir, m := newPreV1Repo(t)
	want := needsUpgradeLine(dir, m) + "\n"
	if strings.Count(want, "\n") != 1 || !strings.Contains(want, "satelle upgrade --archive") || !strings.Contains(want, "the skill it writes") || strings.Contains(want, "satelle-upgrade") {
		t.Fatalf("the line is not one line naming the command and no skill: %q", want)
	}
	noDump := func(t *testing.T, raw string) {
		t.Helper()
		for _, bad := range []string{"unknown key", "configuration is invalid", "satelle doctor"} {
			if strings.Contains(raw, bad) {
				t.Errorf("output holds %q:\n%s", bad, raw)
			}
		}
	}
	type envelope struct {
		Hook struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
		Message *string `json:"systemMessage"`
	}
	hookRun := func(t *testing.T, verb, harness string) (envelope, string) {
		t.Helper()
		args := []string{"hook", verb}
		if harness != "" {
			args = append(args, "--harness", harness)
		}
		out, err := run(t, fmt.Sprintf(`{"session_id":"s-old","cwd":%q}`, dir), args...)
		if err != nil {
			t.Fatalf("hook %v: %v\n%s", args, err, out)
		}
		var env envelope
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("hook %v output: %v\n%s", args, err, out)
		}
		return env, out
	}

	t.Run("claude", func(t *testing.T) {
		ctx, msg, raw := hookContextText(t, dir)
		if ctx != want || msg != want {
			t.Errorf("additionalContext %q, systemMessage %q, want both %q", ctx, msg, want)
		}
		noDump(t, raw)
	})
	t.Run("pi", func(t *testing.T) {
		env, raw := hookRun(t, "context", "pi")
		if env.Hook.Context != want || env.Message == nil || *env.Message != want {
			t.Errorf("pi:\n%s", raw)
		}
		noDump(t, raw)
	})
	t.Run("grok", func(t *testing.T) {
		env, raw := hookRun(t, "context", "grok")
		if env.Hook.Context != "" || env.Message == nil || *env.Message != want {
			t.Errorf("grok:\n%s", raw)
		}
		noDump(t, raw)
	})
	t.Run("cursor", func(t *testing.T) {
		payload := `{"conversation_id":"c-old","generation_id":"c-old","session_id":"c-old","cursor_version":"2026.11.05-86047df","workspace_roots":[` + jsonString(dir) + `],"hook_event_name":"sessionStart"}`
		raw, doc := cursorAnswer(t, payload, "context")
		if len(doc) != 1 || doc["additional_context"] != want {
			t.Errorf("cursor answer %s, want only additional_context %q", raw, want)
		}
		noDump(t, raw)
	})
	t.Run("claude prompt", func(t *testing.T) {
		env, raw := hookRun(t, "prompt", "")
		if env.Hook.Context != want || env.Message != nil {
			t.Errorf("prompt:\n%s", raw)
		}
		noDump(t, raw)
	})
	t.Run("a v1 repo is unchanged", func(t *testing.T) {
		ctx, _, _ := hookContextText(t, f.dir)
		hasAll(t, "v1 session start", ctx, append([]string{"satelle session: s-hook"}, guidanceLines(t, f.dir)...)...)
	})
}

const (
	indexNonceA   = "nonce-index-a17c"
	indexNonceB   = "nonce-index-b52e"
	indexReadLine = "Read each of these files in full before acting"
)

func indexFixture(t *testing.T) *doctorFixture {
	t.Helper()
	f := newDoctorFixture(t)
	writeFile(t, filepath.Join(f.dir, ".satelle", "skills", "inject-described.md"), "---\nname: inject-described\ndescription: a described probe\n---\n\n"+indexNonceA+"\n")
	writeFile(t, filepath.Join(f.dir, "plain.md"), "# Plain title\n\n"+indexNonceB+"\n")
	writeHookSettings(t, f.dir, "inject = [\".satelle/skills/inject-described.md\", \"plain.md\", \"missing.md\"]\n")
	id := createID(t, "story", "create", "--title", "seated work")
	must(t, "story", "seat", id, "--session", "s-hook")
	writeFile(t, filepath.Join(f.dir, "FAIL"), "one\n")
	return f
}

func (f *doctorFixture) limit(t *testing.T, harness string, bytes int) {
	t.Helper()
	writeFile(t, filepath.Join(f.dir, ".satelle", kernel.HarnessFile), fmt.Sprintf("[%s]\ncontext_limit_bytes = %d\n", harness, bytes))
}

func (f *doctorFixture) context(t *testing.T, harness string) (ctx, raw string) {
	t.Helper()
	payload := fmt.Sprintf(`{"session_id":"s-hook","cwd":%q,"workspace_roots":[%q],"hook_event_name":"sessionStart"}`, f.dir, f.dir)
	raw, err := run(t, payload, "hook", "context", "--harness", harness)
	if err != nil {
		t.Fatalf("hook context --harness %s: %v\n%s", harness, err, raw)
	}
	var env struct {
		Hook struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
		Cursor string `json:"additional_context"`
		Grok   string `json:"systemMessage"`
		Agy    []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("hook context --harness %s: %v\n%s", harness, err, raw)
	}
	switch harness {
	case hook.Cursor:
		return env.Cursor, raw
	case hook.Grok:
		return env.Grok, raw
	case hook.Agy:
		if len(env.Agy) == 0 {
			return "", raw
		}
		return env.Agy[0].SystemMessage.SystemMessage, raw
	}
	return env.Hook.Context, raw
}

func doctorBlockOf(t *testing.T, ctx string) string {
	t.Helper()
	i := strings.Index(ctx, "satelle doctor:")
	if i < 0 {
		t.Fatalf("no doctor block:\n%s", ctx)
	}
	block, _, _ := strings.Cut(ctx[i:], "\n\n")
	return block
}

func TestHookContextIndexesWhenOverTheLimit(t *testing.T) {
	f := indexFixture(t)
	guidance := guidanceLines(t, f.dir)
	for _, h := range []string{hook.Claude, hook.Cursor, hook.Grok} {
		if err := os.Remove(filepath.Join(f.dir, ".satelle", kernel.HarnessFile)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		inlineCtx, inline := f.context(t, h)
		hasAll(t, h+" inline", inlineCtx, indexNonceA, indexNonceB)
		f.limit(t, h, len(inline)-1)
		ctx, raw := f.context(t, h)
		at := 0
		for _, want := range []string{
			"satelle session: s-hook", "seated work", guidance[len(guidance)-1], "satelle doctor:", "check:fixture-check (1): one",
			indexReadLine, "inlined they are over " + h + "'s configured session-start limit",
			"  .satelle/skills/inject-described.md — a described probe\n", "  plain.md — Plain title\n", "  missing.md — unreadable: ",
		} {
			i := strings.Index(ctx[at:], want)
			if i < 0 {
				t.Fatalf("%s: the index form lacks %q after offset %d:\n%s", h, want, at, ctx)
			}
			at += i + len(want)
		}
		hasNone(t, h+" index", raw, indexNonceA, indexNonceB)
		if got, want := doctorBlockOf(t, ctx), doctorBlockOf(t, inlineCtx); got != want {
			t.Errorf("%s: the index form's doctor block differs from the inline form's:\n%s\n--\n%s", h, got, want)
		}
		f.limit(t, h, 1)
		if _, whole := f.context(t, h); whole != raw || len(whole) <= 1 {
			t.Errorf("%s: at limit 1 the index form is not printed whole:\n%s", h, whole)
		}
	}
}

func TestHookContextInlinesWhenItFits(t *testing.T) {
	f := indexFixture(t)
	_, inline := f.context(t, hook.Claude)
	hasAll(t, "inline", inline, indexNonceA, indexNonceB)
	for _, over := range []int{0, 1000} {
		f.limit(t, hook.Claude, len(inline)+over)
		if _, raw := f.context(t, hook.Claude); raw != inline {
			t.Errorf("a limit %d over the inline size changed the output:\n%s", over, raw)
		}
	}
	f.limit(t, hook.Claude, len(inline)-1)
	ctx, raw := f.context(t, hook.Claude)
	hasAll(t, "one byte under", ctx, indexReadLine)
	hasNone(t, "one byte under", raw, indexNonceA, indexNonceB)
}

func TestHookContextInlinesWithNoLimitForTheHarness(t *testing.T) {
	f := indexFixture(t)
	ctx, inline := f.context(t, hook.Claude)
	hasAll(t, "no harness.toml", ctx, indexNonceA, indexNonceB)
	hasNone(t, "no harness.toml", ctx, indexReadLine)
	f.limit(t, hook.Pi, 1)
	if _, raw := f.context(t, hook.Claude); raw != inline {
		t.Errorf("a limit for pi changed claude's output:\n%s", raw)
	}
	ctx, raw := f.context(t, hook.Pi)
	hasAll(t, "pi", ctx, indexReadLine, "inlined they are over pi's configured session-start limit")
	hasNone(t, "pi", raw, indexNonceA, indexNonceB)
}

func writeCheck(t *testing.T, f *doctorFixture, script string) {
	t.Helper()
	writeFile(t, filepath.Join(f.dir, ".satelle", "skills", "fixture-check.md"), "---\nname: fixture-check\ntype: check\n---\n\n```sh\n"+script+"\n```\n")
}

func TestDoctorConfiguredCheckPassOutputAsNotes(t *testing.T) {
	checkNotes := func(rep doctorReport) []string {
		var out []string
		for _, n := range rep.Notes {
			if strings.HasPrefix(n, "check:fixture-check:") {
				out = append(out, n)
			}
		}
		return out
	}

	t.Run("pass names the substrate", func(t *testing.T) {
		f := newDoctorFixture(t)
		writeCheck(t, f, "printf '%s\\n' \"$SATELLE_SUBSTRATE_DIR\"\nexit 0")
		rep, text, err := doctorJSON(t)
		if err != nil {
			t.Fatalf("doctor failed: %v\n%s", err, text)
		}
		want, err := filepath.EvalSymlinks(filepath.Join(f.dir, ".satelle"))
		if err != nil {
			t.Fatal(err)
		}
		got := checkNotes(rep)
		if len(got) == 1 {
			if p, err := filepath.EvalSymlinks(strings.TrimPrefix(got[0], "check:fixture-check: ")); err == nil {
				got[0] = "check:fixture-check: " + p
			}
		}
		if wantNotes := []string{"check:fixture-check: " + want}; !slices.Equal(got, wantNotes) {
			t.Errorf("check notes = %q, want %q", got, wantNotes)
		}
	})

	t.Run("pass prints notes", func(t *testing.T) {
		f := newDoctorFixture(t)
		writeCheck(t, f, "printf '  first finding  \\r\\n\\n   \\t  \\n  second finding\\n'\nexit 0")
		r, err := findRepo("")
		if err != nil {
			t.Fatal(err)
		}
		before := digest(t, f.dir, os.Getenv("SATELLE_HOME"), r.Runtime)
		rep, text, err := doctorJSON(t)
		if d := sameDigest(before, digest(t, f.dir, os.Getenv("SATELLE_HOME"), r.Runtime)); len(d) != 0 {
			t.Fatalf("doctor wrote: %v", d)
		}
		if err != nil {
			t.Fatalf("doctor failed: %v\n%s", err, text)
		}
		if len(rep.Issues) != 0 {
			t.Errorf("issues = %+v, want none", rep.Issues)
		}
		wantNotes := []string{
			"check:fixture-check: first finding",
			"check:fixture-check: second finding",
		}
		if got := checkNotes(rep); !slices.Equal(got, wantNotes) {
			t.Errorf("check notes = %q, want %q", got, wantNotes)
		}
		for _, want := range []string{
			"note: check:fixture-check: first finding\n",
			"note: check:fixture-check: second finding\n",
			"no issues\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("text lacks %q:\n%s", want, text)
			}
		}
		if strings.Contains(text, "fix what it names") {
			t.Errorf("passing check printed its fix:\n%s", text)
		}
	})

	t.Run("fail raises issues", func(t *testing.T) {
		f := newDoctorFixture(t)
		writeCheck(t, f, "printf 'first problem\\n\\nsecond problem\\n'\nexit 1")
		rep, text, err := doctorJSON(t)
		if ExitCodeOf(err) != 1 {
			t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, text)
		}
		wantIssues := []doctorIssue{
			{Check: "check:fixture-check", Problem: "first problem", Fix: "fix what it names", Resolve: resolveFixItem, Kind: kindCheckSkillFinding, Repos: []string{}},
			{Check: "check:fixture-check", Problem: "second problem", Fix: "fix what it names", Resolve: resolveFixItem, Kind: kindCheckSkillFinding, Repos: []string{}},
		}
		if !sameIssues(rep.Issues, wantIssues) {
			t.Errorf("issues = %+v, want %+v", rep.Issues, wantIssues)
		}
		if got := checkNotes(rep); len(got) != 0 {
			t.Errorf("failing check added notes: %q", got)
		}
		for _, want := range []string{
			"check:fixture-check: first problem\n  fix: fix what it names\n",
			"check:fixture-check: second problem\n  fix: fix what it names\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("text lacks %q:\n%s", want, text)
			}
		}
	})

	for _, tc := range []struct {
		name, script string
	}{
		{"pass silent", "exit 0"},
		{"pass whitespace only", "printf '\\n   \\t\\n'\nexit 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDoctorFixture(t)
			writeCheck(t, f, tc.script)
			rep, text, err := doctorJSON(t)
			if err != nil {
				t.Fatalf("doctor failed: %v\n%s", err, text)
			}
			if len(rep.Issues) != 0 {
				t.Errorf("issues = %+v, want none", rep.Issues)
			}
			if got := checkNotes(rep); len(got) != 0 {
				t.Errorf("silent check added notes: %q", got)
			}
			if !strings.Contains(text, "no issues") {
				t.Errorf("text lacks %q:\n%s", "no issues", text)
			}
			if strings.Contains(text, "note: check:fixture-check:") {
				t.Errorf("text unexpectedly printed a check note:\n%s", text)
			}
		})
	}

	t.Run("session start ignores check notes", func(t *testing.T) {
		f := newDoctorFixture(t)
		writeCheck(t, f, "printf 'owned by sto_11111111\\nowned by sto_22222222\\n'\nexit 0")
		rep, text, err := doctorJSON(t)
		if err != nil {
			t.Fatalf("doctor failed: %v\n%s", err, text)
		}
		wantNotes := []string{
			"check:fixture-check: owned by sto_11111111",
			"check:fixture-check: owned by sto_22222222",
		}
		if got := checkNotes(rep); !slices.Equal(got, wantNotes) {
			t.Fatalf("check notes = %q, want %q", got, wantNotes)
		}

		ctx, msg, raw := hookContextText(t, f.dir)
		if msg != "" || strings.Contains(raw, "systemMessage") {
			t.Errorf("notes alone produced a systemMessage: msg=%q\n%s", msg, raw)
		}
		if strings.Contains(ctx, "satelle doctor:") || strings.Contains(ctx, "check:fixture-check") {
			t.Errorf("notes alone appeared in session-start context:\n%s", ctx)
		}

		createID(t, "story", "create", "--title", "a drift", "--criteria", "c", "--tag", "drift")
		ctx, msg, _ = hookContextText(t, f.dir)
		if !strings.HasPrefix(msg, "satelle doctor: 1 issue(s)") || strings.Contains(msg, "check:fixture-check") {
			t.Errorf("systemMessage = %q, want 1 issue and no check:fixture-check", msg)
		}
		if !strings.Contains(ctx, "satelle doctor: 1 issue(s)") || strings.Contains(ctx, "check:fixture-check") {
			t.Errorf("context = %q, want 1 issue and no check:fixture-check", ctx)
		}
	})
}

func TestDoctorDirectoryCheckSkillRunsFromWorktree(t *testing.T) {
	f := newDoctorFixture(t)
	skillDir := filepath.Join(f.dir, ".satelle", "skills", "dir-probe")
	writeFile(t, filepath.Join(skillDir, "SKILL.md"), "---\nname: dir-probe\ntype: check\ndescription: directory doctor check\n---\n\n```sh\nsh scripts/probe.sh assets/label.txt\n```\n")
	writeFile(t, filepath.Join(skillDir, "assets", "label.txt"), "probe-asset\n")
	writeFile(t, filepath.Join(skillDir, "scripts", "probe.sh"), "[ -f .satelle/satelle.toml ] || { echo not-in-worktree; exit 2; }\n[ ! -d scripts ] || { echo repo-scripts-exists; exit 2; }\nlabel=$(cat \"$1\")\nif [ -f DIR_FAIL ]; then\n  printf '%s: %s\\n' \"$label\" \"$(cat DIR_FAIL)\"\n  exit 1\nfi\necho \"$label: clean\"\nexit 0\n")
	doctorToml := filepath.Join(f.dir, ".satelle", "doctor.toml")
	cur, err := os.ReadFile(doctorToml)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, doctorToml, string(cur)+"\n[[check]]\nskill = \"dir-probe\"\nfix = \"fix dir probe\"\n")

	rep, text, err := doctorJSON(t)
	if err != nil || len(rep.Issues) != 0 {
		t.Fatalf("clean directory doctor check: err=%v issues=%+v\n%s", err, rep.Issues, text)
	}
	if !slices.Contains(rep.Notes, "check:dir-probe: probe-asset: clean") {
		t.Errorf("notes lack directory check pass line: %v", rep.Notes)
	}

	writeFile(t, filepath.Join(f.dir, "DIR_FAIL"), "broken-in-tree\n")
	rep, text, err = doctorJSON(t)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("failing directory doctor check: exit=%d err=%v\n%s", ExitCodeOf(err), err, text)
	}
	want := doctorIssue{Check: "check:dir-probe", Problem: "probe-asset: broken-in-tree", Fix: "fix dir probe", Resolve: resolveFixItem, Kind: kindCheckSkillFinding, Repos: []string{}}
	if !slices.ContainsFunc(rep.Issues, func(is doctorIssue) bool { return sameIssue(is, want) }) {
		t.Errorf("issues %+v lack %+v", rep.Issues, want)
	}
}
