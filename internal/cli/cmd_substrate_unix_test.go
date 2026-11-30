//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func substrateJSON(t *testing.T, args ...string) substrateReport {
	t.Helper()
	out := must(t, append([]string{"substrate", "report", "--json"}, args...)...)
	var rep substrateReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("substrate report --json: %v\n%s", err, out)
	}
	return rep
}

func fileSize(t *testing.T, p string) int64 {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func TestSubstrateReportSizes(t *testing.T) {
	dir := injectFix(t, true)
	sat := filepath.Join(dir, ".satelle")
	dsk := map[string]string{"SKILL.md": "---\nname: dsk\n---\nA directory skill.\n", "ref/a.txt": "reference\n", "b.sh": "#!/bin/sh\necho b\n"}
	var dskBytes int
	for rel, body := range dsk {
		writeFile(t, filepath.Join(sat, "skills", "dsk", filepath.FromSlash(rel)), body)
		dskBytes += len(body)
	}
	out := must(t, "substrate", "report")
	want := []string{
		fmt.Sprintf("  %d  .satelle/skills/dsk (shared) (3 files)\n", dskBytes),
		fmt.Sprintf("  %d  .satelle/skills/has-ok.md (shared)\n", fileSize(t, filepath.Join(sat, "skills", "has-ok.md"))),
		fmt.Sprintf("  %d  .satelle/skills/work.md (shared)\n", fileSize(t, filepath.Join(sat, "skills", "work.md"))),
		fmt.Sprintf("  %d  .satelle/principles/shared-a.md (shared)\n", fileSize(t, filepath.Join(sat, "principles", "shared-a.md"))),
		fmt.Sprintf("  %d  .satelle/repos/x/principles/p.md (part x)\n", fileSize(t, filepath.Join(sat, "repos", "x", "principles", "p.md"))),
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("report lacks %q:\n%s", w, out)
		}
	}
	if !strings.HasPrefix(out, "skills\n") || !strings.Contains(out, "\nprinciples\n") {
		t.Errorf("report sections:\n%s", out)
	}
}

func TestSubstrateReportGates(t *testing.T) {
	dir := partFixture(t)
	out := must(t, "substrate", "report")
	n := fileSize(t, filepath.Join(dir, ".satelle", "skills", "has-ok.md"))
	for _, w := range []string{
		"  workflow gated (shared)\n",
		fmt.Sprintf("    gate g1 check %d bytes\n      skill %d .satelle/skills/has-ok.md (shared)\n", n, n),
		"  workflow x/infra (part x)\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("report lacks %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "constitution") {
		t.Errorf("a check gate was given the constitution:\n%s", out)
	}
}

func harnessByName(rep substrateReport, h string) (harnessLoad, bool) {
	i := slices.IndexFunc(rep.SessionStart.Harnesses, func(l harnessLoad) bool { return l.Harness == h })
	if i < 0 {
		return harnessLoad{}, false
	}
	return rep.SessionStart.Harnesses[i], true
}

func claudeInUse(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, hook.ConfigDir("claude")), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSubstrateReportSessionStartMatchesTheHook(t *testing.T) {
	dir := injectFix(t, true)
	claudeInUse(t, dir)
	seatRepo(t, "x", "s-x")
	raw := rawHookContext(t, "s-x")
	rep := substrateJSON(t, "--session", "s-x")
	claude, ok := harnessByName(rep, "claude")
	if !ok {
		t.Fatalf("no claude entry: %+v", rep.SessionStart)
	}
	if rep.SessionStart.Session != "s-x" || claude.Bytes != len(raw) {
		t.Errorf("seated on x: %+v, want %d bytes (the hook's)", claude, len(raw))
	}
	if claude.LimitKey != "" || claude.Indexed {
		t.Errorf("no harness.toml, yet %+v", claude)
	}

	none, _ := harnessByName(substrateJSON(t, "--session", "s-none"), "claude")
	if none.Bytes != len(rawHookContext(t, "s-none")) || none.Bytes == claude.Bytes {
		t.Errorf("unseated: %d bytes, the hook prints %d; seated on x: %d", none.Bytes, len(rawHookContext(t, "s-none")), claude.Bytes)
	}

	writeFile(t, filepath.Join(dir, ".satelle", kernel.HarnessFile), "[claude]\ncontext_limit_bytes = 64\n")
	limited, _ := harnessByName(substrateJSON(t, "--session", "s-x"), "claude")
	if !limited.Indexed || limited.LimitBytes != 64 || limited.LimitKey != ".satelle/harness.toml [claude] context_limit_bytes" || limited.Bytes != len(rawHookContext(t, "s-x")) {
		t.Errorf("limited: %+v, hook prints %d bytes", limited, len(rawHookContext(t, "s-x")))
	}
	if limited.InlineBytes <= limited.LimitBytes {
		t.Errorf("indexed, yet inline bytes %d are within the limit", limited.InlineBytes)
	}
	text := must(t, "substrate", "report", "--session", "s-x")
	if !strings.Contains(text, fmt.Sprintf("  claude: %d bytes as an index; %d bytes inline\n    limit 64 bytes (.satelle/harness.toml [claude] context_limit_bytes)\n", limited.Bytes, limited.InlineBytes)) {
		t.Errorf("text session start:\n%s", text)
	}

	cfg, err := kernel.LoadConfig(filepath.Join(dir, ".satelle"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range rep.SessionStart.Harnesses {
		got = append(got, h.Harness)
	}
	if want := harnessesInUse(dir, cfg.Agents); !reflect.DeepEqual(got, want) {
		t.Errorf("harnesses %v, want %v", got, want)
	}
}

type pathState struct {
	Size  int64
	Mode  fs.FileMode
	MTime int64
}

func snapshotTree(t *testing.T, roots ...string) map[string]pathState {
	t.Helper()
	out := map[string]pathState{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			out[p] = pathState{Size: info.Size(), Mode: info.Mode(), MTime: info.ModTime().UnixNano()}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

var textSkillLine = regexp.MustCompile(`^  (\d+)  (\S+) \((shared|part \S+)\)`)
var textGateLine = regexp.MustCompile(`^    gate (\S+) (check|judge) (\d+) bytes$`)
var textHarnessLine = regexp.MustCompile(`^  (\S+): (\d+) bytes`)

func TestSubstrateReportJSONAndWritesNothing(t *testing.T) {
	dir := injectFix(t, true)
	claudeInUse(t, dir)
	seatRepo(t, "x", "s-x")
	writeFile(t, filepath.Join(dir, ".satelle", "skills", "dsk", "SKILL.md"), "---\nname: dsk\n---\nd\n")
	writeFile(t, filepath.Join(dir, ".satelle", "skills", "dsk", "x.txt"), "x\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "fixture")
	home := os.Getenv("HOME")
	status := gittest.Git(t, dir, "status", "--porcelain")
	before := snapshotTree(t, dir, home)

	text := must(t, "substrate", "report", "--session", "s-x")
	rep := substrateJSON(t, "--session", "s-x")

	if after := snapshotTree(t, dir, home); !reflect.DeepEqual(before, after) {
		for p, s := range after {
			if b, ok := before[p]; !ok || b != s {
				t.Errorf("changed: %s %+v -> %+v", p, b, s)
			}
		}
		for p := range before {
			if _, ok := after[p]; !ok {
				t.Errorf("removed: %s", p)
			}
		}
	}
	if got := gittest.Git(t, dir, "status", "--porcelain"); got != status {
		t.Errorf("git status changed: %q -> %q", status, got)
	}

	var files, unref, gates, harnesses []string
	section := ""
	for _, line := range strings.Split(text, "\n") {
		switch {
		case line == "skills" || line == "principles" || line == "unreferenced" || line == "workflows" || line == "session start":
			section = line
		case (section == "skills" || section == "principles") && textSkillLine.MatchString(line):
			m := textSkillLine.FindStringSubmatch(line)
			files = append(files, section+" "+m[2]+" "+m[1])
		case section == "unreferenced" && textSkillLine.MatchString(line):
			m := textSkillLine.FindStringSubmatch(line)
			unref = append(unref, m[2]+" "+m[1])
		case section == "workflows" && textGateLine.MatchString(line):
			m := textGateLine.FindStringSubmatch(line)
			gates = append(gates, m[1]+" "+m[2]+" "+m[3])
		case section == "session start" && textHarnessLine.MatchString(line):
			m := textHarnessLine.FindStringSubmatch(line)
			harnesses = append(harnesses, m[1]+" "+m[2])
		}
	}
	var jFiles, jUnref, jGates, jHarnesses []string
	for _, f := range rep.Unreferenced {
		jUnref = append(jUnref, f.Path+" "+strconv.FormatInt(f.Bytes, 10))
	}
	for _, f := range rep.Skills {
		jFiles = append(jFiles, "skills "+f.Path+" "+strconv.FormatInt(f.Bytes, 10))
	}
	for _, f := range rep.Principles {
		jFiles = append(jFiles, "principles "+f.Path+" "+strconv.FormatInt(f.Bytes, 10))
	}
	for _, w := range rep.Workflows {
		for _, g := range w.Gates {
			jGates = append(jGates, g.Gate+" "+g.Kind+" "+strconv.FormatInt(g.Bytes, 10))
		}
	}
	for _, h := range rep.SessionStart.Harnesses {
		jHarnesses = append(jHarnesses, h.Harness+" "+strconv.Itoa(h.Bytes))
	}
	if !reflect.DeepEqual(files, jFiles) || len(files) == 0 {
		t.Errorf("skills and principles:\ntext %v\njson %v", files, jFiles)
	}
	if !reflect.DeepEqual(unref, jUnref) || !slices.Contains(unref, ".satelle/skills/dsk "+strconv.FormatInt(fileSize(t, filepath.Join(dir, ".satelle", "skills", "dsk", "SKILL.md"))+fileSize(t, filepath.Join(dir, ".satelle", "skills", "dsk", "x.txt")), 10)) {
		t.Errorf("unreferenced:\ntext %v\njson %v", unref, jUnref)
	}
	if !reflect.DeepEqual(gates, jGates) || len(gates) == 0 {
		t.Errorf("gates:\ntext %v\njson %v", gates, jGates)
	}
	if !reflect.DeepEqual(harnesses, jHarnesses) || len(harnesses) == 0 {
		t.Errorf("harnesses:\ntext %v\njson %v", harnesses, jHarnesses)
	}
	if len(rep.Workflows) == 0 || rep.SessionStart.Session != "s-x" {
		t.Errorf("json: %+v", rep)
	}
}

func TestSubstrateReportMarksShadows(t *testing.T) {
	dir := partFixture(t)
	sat := filepath.Join(dir, ".satelle")
	writeFile(t, filepath.Join(sat, "skills", "dup.md"), "same body\n")
	writeFile(t, filepath.Join(sat, "repos", "x", "skills", "dup.md"), "same body\n")
	writeFile(t, filepath.Join(sat, "skills", "drift.md"), "one\ntwo\nthree\n")
	writeFile(t, filepath.Join(sat, "repos", "x", "skills", "drift.md"), "one\nTWO\nthree\nfour\n")
	writeFile(t, filepath.Join(sat, "principles", "pa.md"), "---\nname: pa\n---\nshared\n")
	writeFile(t, filepath.Join(sat, "repos", "x", "principles", "pa.md"), "---\nname: pa\n---\npart\n")
	commitSatelle(t, dir)
	must(t, "validate")

	text := must(t, "substrate", "report")
	for _, w := range []string{
		fmt.Sprintf("  %d  .satelle/repos/x/skills/dup.md (part x) identical to .satelle/skills/dup.md (removable)\n", len("same body\n")),
		fmt.Sprintf("  %d  .satelle/repos/x/skills/drift.md (part x) drifted from .satelle/skills/drift.md (+2 -1 lines)\n", len("one\nTWO\nthree\nfour\n")),
		".satelle/repos/x/principles/pa.md (part x) drifted from .satelle/principles/pa.md (+1 -1 lines)\n",
		"  10  .satelle/skills/dup.md (shared)\n",
	} {
		if !strings.Contains(text, w) {
			t.Errorf("report lacks %q:\n%s", w, text)
		}
	}

	rep := substrateJSON(t)
	want := map[string]kernel.SubstrateShadow{
		".satelle/repos/x/skills/dup.md":    {Mark: kernel.ShadowIdentical, Shared: ".satelle/skills/dup.md"},
		".satelle/repos/x/skills/drift.md":  {Mark: kernel.ShadowDrifted, Shared: ".satelle/skills/drift.md", Added: 2, Removed: 1},
		".satelle/repos/x/principles/pa.md": {Mark: kernel.ShadowDrifted, Shared: ".satelle/principles/pa.md", Added: 1, Removed: 1},
	}
	var jMarks []string
	for _, f := range append(slices.Clone(rep.Skills), rep.Principles...) {
		if f.Part == "" && f.Shadow != nil {
			t.Errorf("shared %s is marked: %+v", f.Path, *f.Shadow)
		}
		if w, ok := want[f.Path]; ok && (f.Shadow == nil || *f.Shadow != w) {
			t.Errorf("%s: shadow %+v, want %+v", f.Path, f.Shadow, w)
		}
		if f.Shadow != nil {
			jMarks = append(jMarks, fmt.Sprintf("%s %s %s +%d -%d", f.Path, f.Shadow.Mark, f.Shadow.Shared, f.Shadow.Added, f.Shadow.Removed))
		}
	}
	var tMarks []string
	for _, line := range strings.Split(text, "\n") {
		if m := textShadowLine.FindStringSubmatch(line); m != nil {
			added, removed := "0", "0"
			if m[3] == kernel.ShadowDrifted {
				added, removed = m[5], m[6]
			}
			tMarks = append(tMarks, fmt.Sprintf("%s %s %s +%s -%s", m[1], m[3], m[4], added, removed))
		}
	}
	if !reflect.DeepEqual(tMarks, jMarks) || len(tMarks) < len(want) {
		t.Errorf("marks:\ntext %v\njson %v", tMarks, jMarks)
	}
}

func unreferencedSection(t *testing.T, text string) string {
	t.Helper()
	start := strings.Index(text, "\nunreferenced\n")
	end := strings.Index(text, "\nworkflows\n")
	if start < 0 || end < start {
		t.Fatalf("report has no unreferenced section before workflows:\n%s", text)
	}
	return text[start:end]
}

func strayFixture(t *testing.T) string {
	t.Helper()
	dir := injectFix(t, true)
	sat := filepath.Join(dir, ".satelle")
	writeFile(t, filepath.Join(sat, "skills", "stray.md"), "---\nname: stray\n---\nSee [[stray-child]].\n")
	writeFile(t, filepath.Join(sat, "skills", "stray-child.md"), "---\nname: stray-child\n---\nchild\n")
	writeFile(t, filepath.Join(sat, "principles", "stray-p.md"), "---\nname: stray-p\n---\nstray principle\n")
	commitSatelle(t, dir)
	must(t, "validate")
	return dir
}

func TestSubstrateReportUnreferenced(t *testing.T) {
	dir := strayFixture(t)
	sat := filepath.Join(dir, ".satelle")
	sec := unreferencedSection(t, must(t, "substrate", "report"))
	for _, w := range []string{
		fmt.Sprintf("  %d  .satelle/skills/stray.md (shared) skill\n", fileSize(t, filepath.Join(sat, "skills", "stray.md"))),
		fmt.Sprintf("  %d  .satelle/skills/stray-child.md (shared) skill\n", fileSize(t, filepath.Join(sat, "skills", "stray-child.md"))),
		fmt.Sprintf("  %d  .satelle/principles/stray-p.md (shared) principle\n", fileSize(t, filepath.Join(sat, "principles", "stray-p.md"))),
	} {
		if !strings.Contains(sec, w) {
			t.Errorf("unreferenced section lacks %q:\n%s", w, sec)
		}
	}
	for _, used := range []string{".satelle/principles/shared-a.md", ".satelle/skills/has-ok.md", ".satelle/repos/x/principles/p.md"} {
		if strings.Contains(sec, used) {
			t.Errorf("unreferenced section lists %s, which is referenced:\n%s", used, sec)
		}
	}
}

func TestSubstrateReportUnreferencedJSON(t *testing.T) {
	strayFixture(t)
	rep := substrateJSON(t)
	got := map[string]kernel.SubstrateFile{}
	for _, f := range rep.Unreferenced {
		got[f.Name] = f
	}
	for _, n := range []string{"stray", "stray-child"} {
		f, ok := got[n]
		if !ok || f.Kind != kernel.SubstrateSkill || f.Path != ".satelle/skills/"+n+".md" || f.Bytes <= 0 {
			t.Errorf("unreferenced %s: %+v (listed %v)", n, f, ok)
		}
	}
	if f, ok := got["stray-p"]; !ok || f.Kind != kernel.SubstratePrinciple {
		t.Errorf("unreferenced stray-p: %+v (listed %v)", f, ok)
	}
	for _, used := range []string{"shared-a", "has-ok", "p"} {
		if _, ok := got[used]; ok {
			t.Errorf("--json lists %s as unreferenced", used)
		}
	}
}

func TestSubstrateReportUnreferencedEmptyIsAList(t *testing.T) {
	isolate(t)
	must(t, "init")
	out := must(t, "substrate", "report", "--json")
	if !regexp.MustCompile(`"unreferenced":\s*\[\]`).MatchString(out) {
		t.Errorf("a fresh init's --json does not carry an empty unreferenced list:\n%s", out)
	}
}

var textShadowLine = regexp.MustCompile(`^  \d+  (\S+) \((part \S+)\)(?: \(\d+ files\))? (identical|drifted) (?:to|from) (\S+)(?: \(removable\)| \(\+(\d+) -(\d+) lines\))$`)

func TestHelpListsSubstrate(t *testing.T) {
	isolate(t)
	if out := must(t, "help"); !regexp.MustCompile(`(?m)^  substrate\s+Measure the substrate`).MatchString(out) {
		t.Errorf("help does not list substrate:\n%s", out)
	}
}

func TestHelpSubstrateNamesReport(t *testing.T) {
	isolate(t)
	if out := must(t, "help", "substrate"); !regexp.MustCompile(`(?m)^Available Commands:\n  report\s`).MatchString(out) {
		t.Errorf("help substrate does not name report:\n%s", out)
	}
}
