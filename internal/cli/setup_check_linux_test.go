//go:build linux

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/reporeg"
)

const setupHead = "+++\ntype = \"workspace-setup\"\nworkspace = \"acme\"\n\n[factory]\nname = \"factory\"\norigin = \"https://github.com/example/factory\"\n\n"

func writeChecklist(t *testing.T, p, front string) {
	t.Helper()
	writeFile(t, p, setupHead+front+"+++\n\n# Set up this machine\n\nInstall Git.\n")
}

func setupCheck(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return run(t, "", append([]string{"setup", "check"}, args...)...)
}

func checklistRepos(names ...string) string {
	var b strings.Builder
	for _, n := range names {
		b.WriteString("[[repos]]\nname = \"" + n + "\"\norigin = \"https://github.com/example/" + n + "\"\nbase = \"main\"\n\n")
	}
	return b.String()
}

func lineWith(out, prefix string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

func TestSetupCheckToolLines(t *testing.T) {
	f := newDoctorFixture(t)
	writeProbeWorkflow(t, f.dir, answeringAgent(t), answeringAgent(t))
	list := filepath.Join(t.TempDir(), "checklist.md")
	writeChecklist(t, list, "[[tools]]\nname = \"present\"\ncheck = \"true\"\n\n[[tools]]\nname = \"absent\"\ncheck = \"echo no-such-tool-here >&2; exit 3\"\n\n[[tools]]\nname = \"silent\"\ncheck = \"exit 1\"\n")
	out, err := setupCheck(t, list)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, out)
	}
	if !strings.HasPrefix(out, "checklist "+list+" (factory https://github.com/example/factory, satelle.dev workspace acme)\n") {
		t.Errorf("header:\n%s", out)
	}
	for _, want := range []string{"PASS tool present", "FAIL tool absent (exit 3)", "    no-such-tool-here", "FAIL tool silent (exit 1)", "    (printed nothing)", "agents probe not run: 2 line(s) failed", "1 passed, 2 failed"} {
		if !hasLine(out, want) {
			t.Errorf("no line %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "FAIL tool absent (exit 3)\n    no-such-tool-here\n") {
		t.Errorf("the check output does not follow its FAIL line:\n%s", out)
	}
}

func TestSetupCheckAllPassExitsZero(t *testing.T) {
	f := newDoctorFixture(t)
	writeProbeWorkflow(t, f.dir, answeringAgent(t), answeringAgent(t))
	list := filepath.Join(t.TempDir(), "checklist.md")
	writeChecklist(t, list, "[[tools]]\nname = \"sh\"\ncheck = \"command -v sh\"\n")
	out, err := setupCheck(t, list)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, ", 0 failed\n") || !hasLine(out, "PASS tool sh") {
		t.Errorf("output:\n%s", out)
	}
}

func TestSetupCheckRepoLines(t *testing.T) {
	f := newDoctorFixture(t)
	writeProbeWorkflow(t, f.dir, answeringAgent(t), answeringAgent(t))
	writeFile(t, filepath.Join(f.dir, ".satelle", "repos.toml"), `[repos.alpha]
origin = "https://github.com/example/alpha"

[repos.beta]
origin = "https://github.com/example/beta"

[repos.delta]
origin = "https://github.com/example/delta"

[repos.epsilon]
origin = "https://github.com/example/epsilon"

[repos.zeta]
origin = "https://github.com/example/zeta"
`)
	alpha := checkoutWith(t, "https://github.com/example/alpha")
	beta := checkoutWith(t, "https://github.com/example/other")
	gone := filepath.Join(canonical(t.TempDir()), "gone")
	writeChecklist(t, filepath.Join(f.dir, ".satelle", "workspace-setup.md"), checklistRepos("alpha", "beta", "delta", "epsilon", "gamma")+"[[repos]]\nname = \"zeta\"\norigin = \"git@github.com:example/zeta-fork.git\"\n")
	commitAll(t, f.dir, "repos and checklist")
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, reporeg.LocalFilePath(r.DataDir), "[repos.alpha]\npath = \""+alpha+"\"\n\n[repos.beta]\npath = \""+beta+"\"\n\n[repos.epsilon]\npath = \""+gone+"\"\n")

	out, err := setupCheck(t)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, out)
	}
	if !hasLine(out, "PASS repo alpha (https://github.com/example/alpha) at "+alpha) {
		t.Errorf("alpha:\n%s", out)
	}
	cases := []struct{ prefix, want string }{
		{"FAIL repo beta (https://github.com/example/beta): ", "has origin https://github.com/example/other"},
		{"FAIL repo delta (https://github.com/example/delta): ", "no local checkout mapped"},
		{"FAIL repo epsilon (https://github.com/example/epsilon): ", "does not exist"},
		{"FAIL repo gamma (https://github.com/example/gamma): ", ".satelle/repos.toml does not register it"},
		{"FAIL repo zeta (git@github.com:example/zeta-fork.git): ", ".satelle/repos.toml registers it with origin https://github.com/example/zeta"},
	}
	for _, c := range cases {
		if l := lineWith(out, c.prefix); !strings.Contains(l, c.want) {
			t.Errorf("no %q line with %q in:\n%s", c.prefix, c.want, out)
		}
	}
	if !hasLine(out, "agents probe not run: 5 line(s) failed") {
		t.Errorf("probe ran:\n%s", out)
	}
}

func TestSetupCheckRefusesBadFrontMatter(t *testing.T) {
	newDoctorFixture(t)
	marker := filepath.Join(t.TempDir(), "ran")
	cases := []struct{ name, doc, want string }{
		{"no factory", "+++\ntype = \"workspace-setup\"\n[[tools]]\nname = \"m\"\ncheck = \"touch " + marker + "\"\n+++\n", "front matter: factory: is required"},
		{"bad toml", "+++\ntype = \"workspace-setup\"\nfactory = \n[[tools]]\nname = \"m\"\ncheck = \"touch " + marker + "\"\n+++\n", "front matter: not valid TOML at line 3"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			list := filepath.Join(t.TempDir(), "checklist.md")
			writeFile(t, list, c.doc)
			out, err := setupCheck(t, list)
			if ExitCodeOf(err) != 1 || err == nil {
				t.Fatalf("exit %d (%v)", ExitCodeOf(err), err)
			}
			if !strings.Contains(err.Error(), list+": ") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q", err)
			}
			if strings.Contains(out, "PASS ") || strings.Contains(out, "FAIL ") {
				t.Errorf("a check ran:\n%s", out)
			}
			if _, serr := os.Stat(marker); serr == nil {
				t.Error("the tool check ran")
			}
		})
	}
}

func TestSetupCheckProbesAgentsOnlyAfterEveryLinePasses(t *testing.T) {
	t.Run("default temp dir", func(t *testing.T) {
		probesAgentsOnly(t)
	})
	t.Run("temp dir holding sync", func(t *testing.T) {
		dir, err := os.MkdirTemp("", "satelle-tmp-s0sync-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		t.Setenv("TMPDIR", dir)
		t.Setenv("GOTMPDIR", dir)
		out := probesAgentsOnly(t)
		if !strings.Contains(lineWith(out, "checklist "), "sync") {
			t.Fatalf("the TMPDIR holding sync did not reach the checklist path:\n%s", out)
		}
	})
}

func doctorCheckLine(out string) string {
	for _, check := range []string{checkUnknownKeysName, "sync"} {
		for _, shape := range []string{"", "PASS ", "FAIL ", "SKIP ", "    "} {
			if l := lineWith(out, shape+check+": "); l != "" {
				return l
			}
		}
	}
	return ""
}

func TestSetupCheckDoctorCheckLineMatchesWholeLines(t *testing.T) {
	head := "checklist /var/tmp/satelle-tmp-h-s0sync/x/checklist.md (factory https://github.com/example/factory, satelle.dev workspace acme)\n"
	agents := "PASS agent probe-coder (/var/tmp/satelle-tmp-h-s0sync/bin/agent, answered in 0s)\nPASS agent probe-judge (/var/tmp/satelle-tmp-h-s0sync/bin/judge, answered in 0s)\n"
	tail := "1 passed, 0 failed\n"
	for _, l := range []string{
		"unknown-keys: .satelle/doctor.toml: no_such_doctor_key",
		"sync: satelle-sync.timer is inactive",
		"FAIL sync: satelle-sync.timer is inactive",
		"FAIL unknown-keys: no_such_doctor_key",
		"    sync: satelle-sync.timer is inactive",
	} {
		if got := doctorCheckLine(head + agents + l + "\n" + tail); got != l {
			t.Errorf("doctor line %q not matched: got %q", l, got)
		}
	}
	if got := doctorCheckLine(head + agents + "PASS tool sh\n" + tail); got != "" {
		t.Errorf("a clean output under a temp path holding sync matched %q", got)
	}
}

func probesAgentsOnly(t *testing.T) string {
	t.Helper()
	f := newDoctorFixture(t)
	writeProbeWorkflow(t, f.dir, answeringAgent(t), answeringAgent(t))
	doctorToml := filepath.Join(f.dir, ".satelle", "doctor.toml")
	writeFile(t, doctorToml, "no_such_doctor_key = true\n"+fileText(t, doctorToml))
	commitAll(t, f.dir, "an unknown doctor key")
	writeFile(t, f.timerState, "inactive\n")
	if _, err := run(t, "", "doctor"); ExitCodeOf(err) != 1 {
		t.Fatalf("doctor exit %d, want 1: its other checks must fail in this fixture", ExitCodeOf(err))
	}
	list := filepath.Join(t.TempDir(), "checklist.md")
	writeChecklist(t, list, "[[tools]]\nname = \"sh\"\ncheck = \"true\"\n")
	out, err := setupCheck(t, list)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, p := range []string{"PASS agent probe-coder (", "PASS agent probe-judge ("} {
		if lineWith(out, p) == "" {
			t.Errorf("no %q line in:\n%s", p, out)
		}
	}
	if l := doctorCheckLine(out); l != "" {
		t.Errorf("doctor's other checks show %q in:\n%s", l, out)
	}
	return out
}

func TestSetupCheckFailsEachBindingNotOk(t *testing.T) {
	cases := []struct{ name, judge, want string }{
		{"missing", missingAgent, "is missing on this machine"},
		{"does not answer", "", "does not answer a probe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newDoctorFixture(t)
			judge := c.judge
			if judge == "" {
				judge = fakeAgent(t, "exit 1\n")
			}
			writeProbeWorkflow(t, f.dir, answeringAgent(t), judge)
			list := filepath.Join(t.TempDir(), "checklist.md")
			writeChecklist(t, list, "")
			out, err := setupCheck(t, list)
			if ExitCodeOf(err) != 1 {
				t.Fatalf("exit %d, want 1 (%v)\n%s", ExitCodeOf(err), err, out)
			}
			if l := lineWith(out, "FAIL agent probe-judge: "); !strings.Contains(l, c.want) {
				t.Errorf("no judge FAIL with %q in:\n%s", c.want, out)
			}
			if lineWith(out, "PASS agent probe-coder (") == "" {
				t.Errorf("no coder PASS in:\n%s", out)
			}
		})
	}
}

func TestSetupCheckSkipsProbeWhenALineFails(t *testing.T) {
	f := newDoctorFixture(t)
	coder := answeringAgent(t)
	writeProbeWorkflow(t, f.dir, coder, answeringAgent(t))
	list := filepath.Join(t.TempDir(), "checklist.md")
	writeChecklist(t, list, "[[tools]]\nname = \"absent\"\ncheck = \"exit 1\"\n")
	out, err := setupCheck(t, list)
	if ExitCodeOf(err) != 1 {
		t.Fatalf("exit %d (%v)", ExitCodeOf(err), err)
	}
	if !hasLine(out, "agents probe not run: 1 line(s) failed") || strings.Contains(out, "agent probe-") {
		t.Errorf("output:\n%s", out)
	}
	if _, serr := os.Stat(coder + ".count"); serr == nil {
		t.Error("the probe started the coder")
	}
}

func TestSetupCheckWithoutAFileOutsideARepo(t *testing.T) {
	isolate(t)
	if r, err := findRepo(""); err == nil {
		t.Skipf("a .satelle above the temp dir (%s) makes it a repo", r.DataDir)
	}
	_, err := setupCheck(t)
	if err == nil || !strings.Contains(err.Error(), "no checklist given and no .satelle here") {
		t.Fatalf("err %v", err)
	}
}
