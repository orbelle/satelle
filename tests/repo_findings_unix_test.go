//go:build integration && unix

package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/integration"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	sub "github.com/bobmcallan/satelle/internal/substrate"
	"github.com/bobmcallan/satelle/internal/substratetest"
)

const repoFindingsGolden = "testdata/repo_findings.golden"

const (
	findingsTreeVar  = "SATELLE_FINDINGS_TREE"
	findingsBinVar   = "SATELLE_FINDINGS_BIN"
	findingsWriteVar = "SATELLE_FINDINGS_WRITE"
)

const findingsCaptureCommand = findingsTreeVar + "=<base worktree> " + findingsBinVar + "=<binary built from it> " + findingsWriteVar + "=1 go test -tags integration -run '^TestRepoFindingsMatchTheRecordedBase$' ./tests/"

var machineChecks = []string{"versions", "upgrade", "sync", "seats"}

var contextBytes = regexp.MustCompile(`session-start context is [0-9]+ bytes`)

func TestRepoFindingsMatchTheRecordedBase(t *testing.T) {
	tree := os.Getenv(findingsTreeVar)
	if tree == "" {
		tree = ".."
	}
	bin := satelleBin
	if b := os.Getenv(findingsBinVar); b != "" {
		bin = b
	}
	write := os.Getenv(findingsWriteVar) == "1"

	s := newSandbox(t)
	s.path = append([]string{filepath.Dir(bin)}, s.path...)
	copyCheckout(t, tree, s.dir)
	s.git("add", "-A")
	s.git("commit", "-q", "-m", "this repo's tree")
	standInAgents(t, s)

	got := repoFindings(t, s, bin)
	derived := derivedFindings(t, s)
	if write {
		head := gittest.Git(t, tree, "rev-parse", "HEAD")
		recorded := withoutLines(got, derived)
		body := "# base: " + head + "\n# captured by: " + findingsCaptureCommand + "\n" + strings.Join(recorded, "\n") + "\n"
		if err := os.WriteFile(repoFindingsGolden, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s: %d lines (%d derived from the substrate left out)", repoFindingsGolden, len(recorded), len(got)-len(recorded))
		return
	}
	golden := readGolden(t)
	want := append(slices.Clone(golden), derived...)
	assertFindings(t, got, want, "this repo's findings")

	t.Run("a part's cancel reviewer is compared", func(t *testing.T) {
		if _, ok := sandboxConfig(t, s).Agents[partCancelAgent]; !ok {
			appendAgents(t, s, "\n[agents.\""+partCancelAgent+"\"]\ncommand = \"agy\"\nmodel = \"fixture-model\"\ntools = [\"Read\", \"Grep\", \"Glob\"]\n")
		}
		setCancelPanel(t, s, partCancelAgent)
		standInAgents(t, s)
		derived := derivedFindings(t, s)
		if !slices.ContainsFunc(derived, func(l string) bool { return strings.HasPrefix(l, "doctor note agents: "+partCancelAgent+" resolves ") }) {
			t.Fatalf("the derived findings carry no agents note for %s:\n%s", partCancelAgent, strings.Join(derived, "\n"))
		}
		assertFindings(t, repoFindings(t, s, bin), append(slices.Clone(golden), derived...), "with "+partCancelAgent+" on the cancel panel the findings")
	})

	t.Run("a substrate with other reviewers and another harness", func(t *testing.T) {
		inUse := sandboxHarnesses(t, s, sandboxConfig(t, s))
		if len(inUse) == 0 {
			t.Fatal("no harness is in use in this substrate")
		}
		other := ""
		for _, h := range hook.Harnesses {
			if !slices.Contains(inUse, h) {
				other = h
				break
			}
		}
		const extra, otherAgent = "fixture-extra-reviewer", "fixture-other-harness"
		binding := func(name, cli string) string {
			return "\n[agents.\"" + name + "\"]\ncommand = \"" + cli + "\"\nmodel = \"fixture-model\"\ntools = [\"Read\", \"Grep\", \"Glob\"]\n"
		}
		added := []string{extra}
		bindings := binding(extra, harnessCLI(t, inUse[0]))
		if other != "" {
			added = append(added, otherAgent)
			bindings += binding(otherAgent, harnessCLI(t, other))
		}
		appendAgents(t, s, bindings)
		setCancelPanel(t, s, added...)
		standInAgents(t, s)
		derived := derivedFindings(t, s)
		for _, name := range added {
			if !slices.ContainsFunc(derived, func(l string) bool { return strings.HasPrefix(l, "doctor note agents: "+name+" resolves ") }) {
				t.Errorf("the derived findings carry no agents note for %s", name)
			}
		}
		if other != "" && !slices.ContainsFunc(derived, func(l string) bool { return strings.HasPrefix(l, "doctor issue harness | "+other+": ") }) {
			t.Errorf("the derived findings carry no harness issue for %s, now in use", other)
		}
		for _, l := range derived {
			if list, ok := strings.CutPrefix(l, "doctor note harness: not wired: "); ok && other != "" && slices.Contains(strings.Split(strings.SplitN(list, " (", 2)[0], ", "), other) {
				t.Errorf("the derived not-wired note still names %s: %s", other, l)
			}
		}
		if t.Failed() {
			t.Fatalf("derived findings:\n%s", strings.Join(derived, "\n"))
		}
		assertFindings(t, repoFindings(t, s, bin), append(slices.Clone(golden), derived...), "with "+strings.Join(added, " and ")+" on the cancel panel the findings")
	})

	t.Run("dated key is live", func(t *testing.T) {
		const probe = ".satelle/skills/zz-dated-probe.md"
		s.write(probe, "---\nname: zz-dated-probe\ntype: skill\ndescription: A dated history line.\n---\n\n- 2026-11-08: released v1.0.57\n")
		assertFindings(t, repoFindings(t, s, bin), want, "with this repo's volatile.toml and the dated probe the findings")
		vt := filepath.Join(s.dir, ".satelle", "volatile.toml")
		b, err := os.ReadFile(vt)
		if err != nil {
			t.Fatal(err)
		}
		var kept []string
		removed := false
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "dated =") {
				removed = true
				continue
			}
			kept = append(kept, l)
		}
		if !removed {
			t.Fatal("this repo's volatile.toml has no dated key")
		}
		s.write(".satelle/volatile.toml", strings.Join(kept, "\n"))
		v, d := validateJSON(t, s, bin), doctorJSON(t, s, bin)
		if !slices.ContainsFunc(v.Volatile, func(f sub.Finding) bool { return f.File == probe }) {
			t.Errorf("dated removed: validate lists no volatile finding in %s: %+v", probe, v.Volatile)
		}
		if !slices.ContainsFunc(d.Issues, func(is doctorIssueJSON) bool {
			return is.Check == sub.VolatileField && strings.HasPrefix(is.Problem, probe+":")
		}) {
			t.Errorf("dated removed: doctor reports no volatile issue in %s: %+v", probe, d.Issues)
		}
	})
}

func TestRepoHasNoUnreferencedSkill(t *testing.T) {
	s := newSandbox(t)
	copyCheckout(t, "..", s.dir)
	s.git("add", "-A")
	s.git("commit", "-q", "-m", "this repo's tree")

	v := validateJSON(t, s, satelleBin)
	if !v.Valid || v.code != 0 || len(v.SkillWarnings) != 0 {
		t.Fatalf("validate on this repo: valid %v, exit %d, skill_warnings %+v, problems %v, substrate %+v", v.Valid, v.code, v.SkillWarnings, v.Problems, v.Substrate)
	}

	s.write(".satelle/skills/zz-orphan-probe.md", "---\nname: zz-orphan-probe\ntype: skill\ndescription: A skill nothing names.\n---\n\nbody\n")
	v = validateJSON(t, s, satelleBin)
	if !v.Valid || v.code != 0 || len(v.SkillWarnings) != 1 || v.SkillWarnings[0].Skill != "zz-orphan-probe" {
		t.Fatalf("validate with an unnamed probe skill: valid %v, exit %d, skill_warnings %+v", v.Valid, v.code, v.SkillWarnings)
	}

	for _, name := range []string{"land", "satelle-lessons", "satelle-design-review", "satelle-integration-review", "satelle-story-release-review"} {
		p := filepath.Join(substratetest.Root(t), "skills", name+".md")
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s exists (%v), want it deleted", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(substratetest.Root(t), "skills", "README.md")); err != nil {
		t.Errorf("the skills README: %v", err)
	}
}

func copyCheckout(t *testing.T, tree, dst string) {
	t.Helper()
	out, err := gittest.Command(t, tree, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Fatalf("git ls-files in %s: %v", tree, err)
	}
	own := filepath.Clean(tree) == ".."
	srcs := map[string]string{}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" || own && (rel == ".satelle" || strings.HasPrefix(rel, ".satelle/")) {
			continue
		}
		srcs[rel] = filepath.Join(tree, filepath.FromSlash(rel))
	}
	if own {
		for _, rel := range substratetest.Files(t) {
			srcs[rel] = substratetest.Path(t, rel)
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(srcs)) {
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			t.Fatalf("copyCheckout: %s is outside the checkout", rel)
		}
		src := srcs[rel]
		fi, err := os.Lstat(src)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(src)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(link, to); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, to, string(b), fi.Mode().Perm())
	}
}

type validateReport struct {
	Valid         bool          `json:"valid"`
	Problems      []string      `json:"problems"`
	Substrate     []sub.Finding `json:"substrate"`
	Volatile      []sub.Finding `json:"volatile"`
	SkillWarnings []struct {
		Skill string `json:"skill"`
		File  string `json:"file"`
	} `json:"skill_warnings"`
	code int
}

type doctorIssueJSON struct {
	Check   string `json:"check"`
	Problem string `json:"problem"`
	Fix     string `json:"fix"`
	Resolve string `json:"resolve"`
}

type doctorReportJSON struct {
	Issues    []doctorIssueJSON `json:"issues"`
	Unchecked []string          `json:"unchecked"`
	Notes     []string          `json:"notes"`
}

func validateJSON(t *testing.T, s *sandbox, bin string) validateReport {
	t.Helper()
	r := s.exec(bin, "", "validate", "--json")
	var v validateReport
	if err := json.Unmarshal([]byte(r.out), &v); err != nil {
		t.Fatalf("validate --json: exit %d: %v\n%s%s", r.code, err, r.out, r.err)
	}
	v.code = r.code
	return v
}

func doctorJSON(t *testing.T, s *sandbox, bin string, args ...string) doctorReportJSON {
	t.Helper()
	r := s.exec(bin, "", append([]string{"doctor", "--json"}, args...)...)
	var d doctorReportJSON
	if err := json.Unmarshal([]byte(r.out), &d); err != nil {
		t.Fatalf("doctor --json: exit %d: %v\n%s%s", r.code, err, r.out, r.err)
	}
	return d
}

func repoFindings(t *testing.T, s *sandbox, bin string) []string {
	t.Helper()
	paths := strings.NewReplacer(s.dir, "<repo>", s.home, "<home>", filepath.Dir(bin), "<bin>").Replace
	norm := func(l string) string {
		return contextBytes.ReplaceAllString(paths(l), "session-start context is <n> bytes")
	}
	group := func(prefix string, lines []string) []string {
		out := make([]string, 0, len(lines))
		for _, l := range lines {
			out = append(out, norm(prefix+l))
		}
		slices.Sort(out)
		return out
	}

	v := validateJSON(t, s, bin)
	out := []string{fmt.Sprintf("validate exit %d", v.code), fmt.Sprintf("validate valid %t", v.Valid)}
	out = append(out, group("validate problem ", v.Problems)...)
	var sub, vol []string
	for _, f := range v.Substrate {
		sub = append(sub, f.String())
	}
	for _, f := range v.Volatile {
		vol = append(vol, f.String())
	}
	out = append(out, group("validate substrate ", sub)...)
	out = append(out, group("validate volatile ", vol)...)

	d := doctorJSON(t, s, bin, "--no-probe")
	if len(d.Unchecked) != 0 {
		t.Fatalf("doctor could not finish checks %v; the comparison needs every check", d.Unchecked)
	}
	var issues, notes []string
	for _, is := range d.Issues {
		if slices.Contains(machineChecks, is.Check) {
			continue
		}
		issues = append(issues, fmt.Sprintf("%s | %s | fix: %s | resolve: %s", is.Check, is.Problem, is.Fix, is.Resolve))
	}
	for _, n := range d.Notes {
		if slices.ContainsFunc(machineChecks, func(c string) bool { return strings.HasPrefix(n, c+":") }) {
			continue
		}
		notes = append(notes, n)
	}
	out = append(out, group("doctor issue ", issues)...)
	out = append(out, group("doctor note ", notes)...)
	return out
}

const partCancelAgent = "fixture-cancel-reviewer"

var cancelPanel = regexp.MustCompile(`(?m)(^skill = "satelle-story-cancel-review"\n)panel = \[[^\]]*\]`)

func sandboxConfig(t *testing.T, s *sandbox) *kernel.Config {
	t.Helper()
	cfg, err := kernel.LoadConfig(filepath.Join(s.dir, ".satelle"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func derivedFindings(t *testing.T, s *sandbox) []string {
	t.Helper()
	return append(substrateFindings(t, s), sandboxPinFinding(t, s), "doctor note origin-pin: delivery items (a registered target) read the factory's rules committed on main and consult no origin pin")
}

func sandboxPinFinding(t *testing.T, s *sandbox) string {
	t.Helper()
	return "doctor note origin-pin: none declared: this factory's own gated moves read the .satelle committed on main; fix: add [repo] origin = \"" + reporeg.DisplayOrigin(s.url) + "\" to .satelle/satelle.toml and land it on main"
}

func substrateFindings(t *testing.T, s *sandbox) []string {
	t.Helper()
	cfg := sandboxConfig(t, s)
	var out []string
	for _, name := range slices.Sorted(maps.Keys(cfg.AgentUses())) {
		b, ok := cfg.Agents[name]
		if !ok || agent.IsSession(b) {
			continue
		}
		if p := b.Placement; p != "" && p != agent.PlaceLocal {
			t.Fatalf("binding %s is placed %s: the findings derivation covers local bindings only", name, p)
		}
		bin := b.Command
		if f := strings.Fields(b.Command); len(f) > 0 {
			bin = f[0]
		}
		out = append(out, fmt.Sprintf("doctor note agents: %s resolves (<home>/agents/%s); not probed (--no-probe)", name, bin))
	}
	inUse := sandboxHarnesses(t, s, cfg)
	if len(inUse) == 0 {
		t.Fatal("the derivation needs at least one harness in use")
	}
	var unwired []string
	for _, h := range hook.Harnesses {
		file, err := hook.File(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(s.dir, filepath.FromSlash(file))); !os.IsNotExist(err) {
			t.Fatalf("%s is in the checkout (%v): the derivation assumes no harness hook file in the checkout", file, err)
		}
		if !slices.Contains(inUse, h) {
			unwired = append(unwired, h)
			continue
		}
		out = append(out, fmt.Sprintf("doctor issue harness | %s: %s is absent | fix: satelle agents install %s | resolve: ", h, file, h))
	}
	if len(unwired) > 0 {
		out = append(out, fmt.Sprintf("doctor note harness: not wired: %s (satelle agents install <harness>)", strings.Join(unwired, ", ")))
	}
	return out
}

func sandboxHarnesses(t *testing.T, s *sandbox, cfg *kernel.Config) []string {
	t.Helper()
	var out []string
	for _, h := range hook.Harnesses {
		run := false
		for _, b := range cfg.Agents {
			if got, ok := hook.ForCLI(agent.Preset(b)); ok && got == h {
				run = true
				break
			}
		}
		if st, err := os.Stat(filepath.Join(s.dir, hook.ConfigDir(h))); run || err == nil && st.IsDir() {
			out = append(out, h)
		}
	}
	return out
}

func harnessCLI(t *testing.T, harness string) string {
	t.Helper()
	for _, a := range integration.Hooks() {
		if a.Name() == harness {
			return a.CLI()
		}
	}
	t.Fatalf("no hook adapter is named %s", harness)
	return ""
}

func appendAgents(t *testing.T, s *sandbox, tables string) {
	t.Helper()
	own := readSandbox(t, s, ".satelle/agents.toml")
	t.Cleanup(func() { s.write(".satelle/agents.toml", own) })
	s.write(".satelle/agents.toml", own+tables)
}

func setCancelPanel(t *testing.T, s *sandbox, names ...string) {
	t.Helper()
	flows, err := filepath.Glob(filepath.Join(s.dir, ".satelle", "workflows", "*.toml"))
	if err != nil {
		t.Fatal(err)
	}
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = strconv.Quote(n)
	}
	panel := "${1}panel = [" + strings.Join(q, ", ") + "]"
	matched := 0
	for _, f := range flows {
		rel, err := filepath.Rel(s.dir, f)
		if err != nil {
			t.Fatal(err)
		}
		b := readSandbox(t, s, rel)
		if !cancelPanel.MatchString(b) {
			continue
		}
		matched++
		t.Cleanup(func() { s.write(rel, b) })
		s.write(rel, cancelPanel.ReplaceAllString(b, panel))
	}
	if matched == 0 {
		t.Fatal("no workflow has a satelle-story-cancel-review panel to set")
	}
}

func assertFindings(t *testing.T, got, want []string, what string) {
	t.Helper()
	if g, w := slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want)); !slices.Equal(g, w) {
		t.Fatalf("%s differ from %s plus the lines derived from the substrate:\n%s", what, repoFindingsGolden, lineDiff(w, g))
	}
}

func withoutLines(lines, drop []string) []string {
	left := slices.Clone(drop)
	var out []string
	for _, l := range lines {
		if i := slices.Index(left, l); i >= 0 {
			left = slices.Delete(left, i, i+1)
			continue
		}
		out = append(out, l)
	}
	return out
}

var agentCommand = regexp.MustCompile(`(?m)^command\s*=\s*"([^"]+)"`)

func standInAgents(t *testing.T, s *sandbox) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, ".satelle", "agents.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.home, "agents")
	for _, m := range agentCommand.FindAllStringSubmatch(string(b), -1) {
		f := strings.Fields(m[1])
		if len(f) == 0 || f[0] == "session" {
			continue
		}
		writeFile(t, filepath.Join(dir, f[0]), "#!/bin/sh\necho \"$0 is a stand-in agent that the findings run never starts\" >&2\nexit 1\n", 0o755)
	}
	s.path = append([]string{dir}, s.path...)
}

func readGolden(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(repoFindingsGolden)
	if err != nil {
		t.Fatalf("%v (capture it: %s)", err, findingsCaptureCommand)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		out = append(out, l)
	}
	return out
}

func lineDiff(want, got []string) string {
	var b bytes.Buffer
	for _, l := range want {
		if !slices.Contains(got, l) {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	}
	for _, l := range got {
		if !slices.Contains(want, l) {
			fmt.Fprintf(&b, "+ %s\n", l)
		}
	}
	if b.Len() == 0 {
		fmt.Fprintf(&b, "(same lines, different order or count: want %d, got %d)\n", len(want), len(got))
	}
	return b.String()
}
