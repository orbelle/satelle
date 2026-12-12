//go:build integration && unix

package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

const driftReview = ".satelle/skills/drift-review.md"

type driftCloseSandbox struct {
	*driftSandbox
	tmp    string
	review string
	repo   string
}

var driftRepoVar = regexp.MustCompile(`SATELLE_DRIFT_REPO='?([A-Za-z0-9._-]+)'?`)

const driftFixCall = "bash scripts/drift-fix.sh"

func newDriftCloseSandbox(t *testing.T) *driftCloseSandbox {
	t.Helper()
	d := newDriftStorySandbox(t)
	tmp := t.TempDir()
	d.env["TMPDIR"] = tmp
	return &driftCloseSandbox{driftSandbox: d, tmp: tmp, review: repoText(t, driftReview)}
}

func newDriftCloseSandboxFor(t *testing.T, review string) *driftCloseSandbox {
	t.Helper()
	c := newDriftCloseSandbox(t)
	c.review = review
	if m := driftRepoVar.FindStringSubmatch(review); m != nil && m[1] != "self" {
		c.repo = m[1]
		c.registerDriftRepo()
	}
	return c
}

func (d *driftCloseSandbox) registerDriftRepo() {
	d.t.Helper()
	x := externalTarget(d.t, "https://github.com/o/"+d.repo)
	writeFile(d.t, filepath.Join(x, "scripts", "drift-fix.sh"), repoText(d.t, "scripts/drift-fix.sh"), 0o755)
	gittest.Git(d.t, x, "add", "-A")
	gittest.Git(d.t, x, "commit", "-q", "-m", "drift-fix.sh")
	d.write(".satelle/repos.toml", "[repos."+d.repo+"]\norigin = \"https://github.com/o/"+d.repo+"\"\n")
	d.write(".satelle/repos.local.toml", "[repos."+d.repo+"]\npath = \""+x+"\"\n")
	d.write(".satelle/repos/"+d.repo+"/satelle.toml", driftRule(d.t))
	d.write(".satelle/repos/"+d.repo+"/workflows/drift.toml", repoText(d.t, ".satelle/workflows/drift.toml"))
	d.must("validate")
	d.git("add", "-A")
	d.git("commit", "-q", "-m", "repo "+d.repo)
	d.pushMain()
	d.releaseOnSubstrate()
}

func (d *driftCloseSandbox) workflow() string {
	if d.repo == "" {
		return "drift"
	}
	return d.repo + "/drift"
}

func (d *driftCloseSandbox) fixFindings(stdin string, args ...string) result {
	d.t.Helper()
	if d.repo == "" {
		return d.driftFix(stdin, args...)
	}
	return d.driftFixFor(d.repo, stdin, args...)
}

func driftReviewNaming(t *testing.T, repo string) string {
	t.Helper()
	named := "SATELLE_DRIFT_REPO='" + repo + "' " + driftFixCall
	own := regexp.MustCompile(driftRepoVar.String()+" ").ReplaceAllString(repoText(t, driftReview), "")
	n := strings.Count(own, driftFixCall)
	if n == 0 {
		t.Fatalf("%s calls no %s", driftReview, driftFixCall)
	}
	review := strings.ReplaceAll(own, driftFixCall, named)
	if strings.Count(review, named) != n {
		t.Fatalf("%s: rewriting %d drift-fix.sh calls to name %s failed", driftReview, n, repo)
	}
	return review
}

func (d *driftCloseSandbox) rd(exe string) string {
	return filepath.Join(d.tmp, "satelle-drift-"+exe)
}

func (d *driftCloseSandbox) substrate(exe, findings, exit string) {
	d.t.Helper()
	if err := os.MkdirAll(d.rd(exe), 0o755); err != nil {
		d.t.Fatal(err)
	}
	writeFile(d.t, filepath.Join(d.rd(exe), "substrate.txt"), findings, 0o644)
	writeFile(d.t, filepath.Join(d.rd(exe), "substrate.exit"), "drift-check exit "+exit+"\n", 0o644)
}

func (d *driftCloseSandbox) step(heading string) result {
	d.t.Helper()
	r := d.exec("bash", "", "-c", shBlockVarIn(d.t, driftReview, d.review, heading, "task", d.drift))
	if r.code != 0 {
		d.t.Fatalf("drift-review %s: exit %d\n%s%s", heading, r.code, r.out, r.err)
	}
	return r
}

func (d *driftCloseSandbox) report(exe string) string {
	d.t.Helper()
	return d.must("execution", "attachment", exe, "drift-report")
}

func reportSection(report, name string) [][]string {
	var out [][]string
	on := false
	for _, l := range strings.Split(report, "\n") {
		if strings.HasPrefix(l, "## ") {
			on = l == "## "+name
			continue
		}
		if on && strings.TrimSpace(l) != "" {
			out = append(out, strings.Split(l, "\t"))
		}
	}
	return out
}

func listed(report, name string) map[string][]string {
	m := map[string][]string{}
	for _, f := range reportSection(report, name) {
		m[f[0]] = f[1:]
	}
	return m
}

func TestDriftReviewClosesWhatTheRunNoLongerFinds(t *testing.T) {
	t.Parallel()
	driftReviewCloses(t, newDriftCloseSandboxFor(t, repoText(t, driftReview)))
}

func TestDriftReviewClosesOnTheRepoItNames(t *testing.T) {
	t.Parallel()
	d := newDriftCloseSandboxFor(t, driftReviewNaming(t, "satelle"))
	if d.repo != "satelle" {
		t.Fatalf("the sandbox registered repo %q, want satelle", d.repo)
	}
	driftReviewCloses(t, d)
}

func driftReviewCloses(t *testing.T, d *driftCloseSandbox) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(driftFindings), "\n")
	cmdLine, conLine := lines[0], lines[1]
	r := d.fixFindings(cmdLine+"\n"+flagLine+"\n"+conLine+"\n", "0.0.1")
	if r.code != 0 {
		t.Fatalf("drift-fix.sh 0.0.1: exit %d\n%s%s", r.code, r.out, r.err)
	}
	older := parseFixed(t, r.out).id
	if wf := d.get(older).Workflow; wf != d.workflow() {
		t.Fatalf("the v0.0.1 item is on %s, want %s", wf, d.workflow())
	}

	exe := d.start(d.drift, stepSeat(t))
	d.substrate(exe, flagLine+"\n", "1")
	out := d.step("## 2.")
	fix := parseFixed(t, out.out).id
	if fix == older {
		t.Fatalf("step 2 rewrote the v0.0.1 item %s instead of raising v0.0.2's", older)
	}
	it := d.get(fix)
	if it.Workflow != d.workflow() {
		t.Fatalf("step 2's item %s is on %s, want %s", fix, it.Workflow, d.workflow())
	}
	if !slices.Contains(it.Tags, "release:v0.0.2") || !slices.Contains(it.Tags, "drift-fix") {
		t.Fatalf("step 2's item %s tags %v, want drift-fix and release:v0.0.2", fix, it.Tags)
	}
	if got := bodyLines(it.Body, "drift-key: "); !slices.Equal(got, []string{flagKey, constitutionKey}) {
		t.Fatalf("v0.0.2's fix item keys %q, want the flag key and the carried constitution key:\n%s", got, it.Body)
	}

	d.step("## 3.")
	rep := d.report(exe)
	gone := listed(rep, "No longer found")
	if len(gone) != 1 || gone[commandKey] == nil || gone[commandKey][0] != older {
		t.Fatalf("step 3's No longer found = %v, want only %s of %s:\n%s", gone, commandKey, older, rep)
	}
	if fi := reportSection(rep, "Fix item"); len(fi) != 3 || fi[0][0] != fix {
		t.Fatalf("step 3's Fix item = %v, want %s and its two keys:\n%s", fi, fix, rep)
	}
	if !strings.Contains(rep, "- scripts/drift-check.sh: drift-check exit 1\n") {
		t.Fatalf("step 3's report has no drift-check exit line:\n%s", rep)
	}
	if runs := d.gateRuns(older); len(runs) != 0 {
		t.Fatalf("%s was presented before step 4: %v", older, runs)
	}

	d.step("## 4.")
	g := latestRun(d.sandbox, older, "drift-resolved")
	if g.Result != "accept" || !strings.Contains(g.Notes, commandKey+" is no longer found by the drift run "+exe) ||
		!strings.Contains(g.Notes, "carried: "+flagKey) || !strings.Contains(g.Notes, "carried: "+constitutionKey) {
		t.Fatalf("v0.0.1's drift-resolved = %s (%q), want accept: the command key resolved, the others carried", g.Result, g.Notes)
	}
	if it := d.get(older); it.Status != "done" || !slices.Contains(it.Tags, "drift-carried-by:"+fix) {
		t.Fatalf("v0.0.1's item is %s with tags %v, want done tagged drift-carried-by:%s", it.Status, it.Tags, fix)
	}
	rep = d.report(exe)
	closed, stayed := listed(rep, "Closed"), listed(rep, "Stayed open")
	if len(closed) != 1 || closed[older] == nil || closed[older][0] != commandKey {
		t.Fatalf("Closed = %v, want only %s:\n%s", closed, older, rep)
	}
	if len(stayed) != 1 || len(stayed[fix]) != 2 || stayed[fix][1] != "the fix item of v0.0.2" {
		t.Fatalf("Stayed open = %v, want only %s, the fix item of v0.0.2:\n%s", stayed, fix, rep)
	}

	d.step("## 3.")
	d.step("## 4.")
	rep = d.report(exe)
	if rows := reportSection(rep, "Closed"); len(rows) != 1 || rows[0][0] != older || rows[0][1] != commandKey {
		t.Fatalf("after a second round of steps 3 and 4, Closed = %v, want the first round's %s once:\n%s", rows, older, rep)
	}
	if stayed := listed(rep, "Stayed open"); len(stayed) != 1 || stayed[fix] == nil {
		t.Fatalf("after a second round, Stayed open = %v, want only %s:\n%s", stayed, fix, rep)
	}

	attach := func(body string) {
		t.Helper()
		if r := d.exec(satelleBin, body, "execution", "attach", exe, "--name", "drift-report", "--type", "text/markdown", "--file", "-"); r.code != 0 {
			t.Fatalf("attach drift-report: exit %d\n%s%s", r.code, r.out, r.err)
		}
	}
	presentRun := func(wantResult, wantNotes string) {
		t.Helper()
		d.run("execution", "set", exe, "--status", "done")
		g := latestRun(d.sandbox, exe, "drift-closures")
		if g.Result != wantResult || !strings.Contains(g.Notes, wantNotes) {
			t.Fatalf("drift-closures = %s (%q), want %s naming %q", g.Result, g.Notes, wantResult, wantNotes)
		}
	}
	good := rep
	stayedLine := fix + "\t" + flagKey + "\tthe fix item of v0.0.2\n"
	omitting := strings.Replace(good, stayedLine, "", 1)
	if omitting == good {
		t.Fatalf("the report has no stayed-open line %q:\n%s", stayedLine, good)
	}
	attach(omitting)
	presentRun("reject", "missing from Stayed open: the open drift item "+fix)
	attach(good)
	d.citeReport(exe)
	presentRun("accept", "1 closed and done, 1 open drift items")
	if st := d.status(exe); st != "done" {
		t.Fatalf("run is %s after the correct report, want done", st)
	}
}

func TestDriftConstitutionRunsOnAPrincipleEdit(t *testing.T) {
	t.Parallel()
	const unchanged = "package x\n\nfunc Foo() {}\n"
	cases := []struct {
		name  string
		extra map[string]string
		want  string
	}{
		{"principle only", map[string]string{"internal/x.go": unchanged, ".satelle/principles/p.md": "# P\n\nQueue entries live in the queue file.\n"}, "accept"},
		{"constitution only", map[string]string{"internal/x.go": unchanged, ".satelle/constitution.md": "# Constitution\n\nAmended.\n"}, "accept"},
		{".version only", map[string]string{"internal/x.go": unchanged}, "skipped"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := newDriftSandbox(t, c.extra)
			exe := d.start(d.drift, stepSeat(t))
			d.run("execution", "set", exe, "--status", "done")
			g := latestRun(d.sandbox, exe, "drift-constitution")
			if g.Result != c.want {
				t.Fatalf("drift-constitution = %s (%q), want %s", g.Result, g.Notes, c.want)
			}
			if c.want == "skipped" && !strings.Contains(g.Notes, "no changed path matches") {
				t.Fatalf("drift-constitution skipped for %q, want no changed path matches", g.Notes)
			}
			ps := prompts(t, d.fake, "constitution")
			if c.want == "skipped" {
				if len(ps) != 0 {
					t.Fatalf("a .version-only release dispatched the constitution judge %d time(s)", len(ps))
				}
				return
			}
			var edited string
			for p := range c.extra {
				if p != "internal/x.go" {
					edited = p
				}
			}
			if len(ps) != 1 || !strings.Contains(ps[0], edited) || strings.Contains(ps[0], "satelle.version: 0.0.2") {
				t.Fatalf("the constitution prompt does not carry the %s hunk alone:\n%s", edited, strings.Join(ps, "\n----\n"))
			}
			sys, err := os.ReadFile(filepath.Join(d.fake, "system.constitution"))
			if err != nil || !strings.Contains(string(sys), "RESOLVED <drift-key> — <evidence>") {
				t.Fatalf("the constitution judge's prompt does not carry the RESOLVED form (%v)", err)
			}
		})
	}
}

func TestDriftReviewStep4FollowsStep3Fence(t *testing.T) {
	md := repoText(t, driftReview)
	i := strings.Index(md, "\n## 3.")
	j := strings.Index(md, "\n## 4.")
	k := strings.Index(md, "\n## 5.")
	if i < 0 || j < i || k < j {
		t.Fatalf("drift-review.md: want ## 3., ## 4. and ## 5. in order (at %d, %d, %d)", i, j, k)
	}
	three := md[i:j]
	if strings.Count(three, "```sh\n") != 1 || !strings.HasSuffix(strings.TrimRight(three, "\n"), "```") {
		t.Fatalf("drift-review.md step 3 does not end with its one sh fence:\n%s", three)
	}
	head, _, ok := strings.Cut(md[j+1:], "```sh\n")
	if !ok || strings.Count(strings.TrimSpace(head), "\n") != 0 {
		t.Fatalf("drift-review.md: step 4's fence does not follow its heading directly:\n%s", head)
	}
	four := md[j:k]
	for _, want := range []string{`bash scripts/drift-fix.sh --close "$fix"`, "## Stayed open", `touch "$rd/closed.txt" "$rd/carried-out.txt"`} {
		if !strings.Contains(four, want) {
			t.Errorf("drift-review.md step 4 lacks %q", want)
		}
	}
}
