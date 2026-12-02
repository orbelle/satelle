package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/substrate"
)

func treeSnapshot(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				out[p] = "dir"
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			b, _ := os.ReadFile(p)
			out[p] = info.ModTime().String() + "\x00" + string(b)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

type assessFixture struct {
	dir, web string
}

func agyAssessFixture(t *testing.T) assessFixture {
	t.Helper()
	dir := isolate(t)
	must(t, "init")
	web, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !reporeg.ShellSafePath(web) {
		t.Fatalf("temp dir %q is not ShellSafePath", web)
	}
	sd := filepath.Join(dir, config.DefaultDataDir)
	putFile(t, filepath.Join(sd, kernel.SkillsDir, "zz-assess", "SKILL.md"), "---\nname: zz-assess\ndescription: assess fixture\n---\n```bash\njq -r .x file | curl -sS https://example.invalid\n```\n")
	putFile(t, filepath.Join(sd, kernel.SkillsDir, "zz-assess", "scripts", "run.sh"), "#!/bin/sh\nset -eu\nhelper() {\n  echo hi\n}\nhelper\ngh pr list\n")
	putFile(t, filepath.Join(sd, kernel.SkillsDir, "zz-assess", "testdata", "t.sh"), "fixturebin\n")
	putFile(t, filepath.Join(sd, kernel.WorkflowsDir, "zz.toml"), "note = '''\n```shell\nmake lint\n```\n'''\n")
	putFile(t, filepath.Join(sd, reporeg.TrackedFile), agyRegistry)
	putFile(t, filepath.Join(sd, kernel.PartsDir, "web", kernel.SkillsDir, "w.md"), "```sh\nnpm ci\n```\n")
	putFile(t, filepath.Join(sd, kernel.PartsDir, "ghost", kernel.SkillsDir, "g.md"), "```sh\nghostbin\n```\n")
	putFile(t, filepath.Join(sd, reporeg.LocalFile), "[repos.web]\npath = \""+web+"\"\n")
	putFile(t, filepath.Join(dir, filepath.FromSlash(agyRootRel)), `{"allow":["command(handwritten)"],"deny":["command(curl)"]}`)
	putFile(t, filepath.Join(dir, filepath.FromSlash(agyWebRel)), `{"allow":[],"deny":["read_url(*)"]}`)
	return assessFixture{dir: dir, web: web}
}

func decodeAssess(t *testing.T, stdout string) (allow, deny []string) {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &top); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	keys := make([]string, 0, len(top))
	for k := range top {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !slices.Equal(keys, []string{"allow", "deny"}) {
		t.Fatalf("stdout keys = %v, want exactly allow and deny\n%s", keys, stdout)
	}
	if err := json.Unmarshal(top["allow"], &allow); err != nil || allow == nil {
		t.Fatalf("allow = %s: %v", top["allow"], err)
	}
	if err := json.Unmarshal(top["deny"], &deny); err != nil || deny == nil {
		t.Fatalf("deny = %s: %v", top["deny"], err)
	}
	return allow, deny
}

func TestAgentsAutoModeAssessAgyControlRepo(t *testing.T) {
	f := agyAssessFixture(t)
	settings := userAgy(t, agySeed)
	before := treeSnapshot(t, f.dir, filepath.Dir(settings), f.web)

	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "agy")
	if err != nil {
		t.Fatalf("assess agy: %v\n%s%s", err, stdout, stderr)
	}
	allow, deny := decodeAssess(t, stdout)
	for _, want := range []string{"command(jq)", "command(gh)", "command(make)", "command(npm)", "command(set)", "read_file(" + f.web + "/**)", "write_file(" + f.web + "/**)"} {
		if !slices.Contains(allow, want) {
			t.Errorf("allow lacks %s: %q", want, allow)
		}
	}
	for _, not := range []string{"command(curl)", "command(ghostbin)", "command(fixturebin)", "command(handwritten)", "command(helper)"} {
		if slices.Contains(allow, not) {
			t.Errorf("allow holds %s: %q", not, allow)
		}
	}
	if !slices.IsSorted(allow) || len(slices.Compact(slices.Clone(allow))) != len(allow) {
		t.Errorf("allow is not sorted and unique: %q", allow)
	}
	for _, r := range allow {
		action, _, _ := strings.Cut(r, "(")
		if action != "command" && action != "read_file" && action != "write_file" {
			t.Errorf("allow rule %q is not command/read_file/write_file", r)
		}
	}
	if want := []string{"command(curl)", "read_url(*)"}; !slices.Equal(deny, want) {
		t.Errorf("deny = %q, want %q", deny, want)
	}
	if strings.Contains(stdout, "unsandboxed(") || strings.Contains(stdout, "hooks") {
		t.Errorf("stdout:\n%s", stdout)
	}
	for _, want := range []string{
		"command(gh) <- .satelle/skills/zz-assess/scripts/run.sh:7\n",
		"command(jq) <- .satelle/skills/zz-assess/SKILL.md:6\n",
		"command(make) <- .satelle/workflows/zz.toml:3\n",
		"command(npm) <- .satelle/repos/web/skills/w.md:2\n",
		"read_file(" + f.web + "/**) <- .satelle/repos.local.toml [repos.web]\n",
		"command(curl) <- .satelle/agy-permissions.json\n",
		"read_url(*) <- .satelle/repos/web/agy-permissions.json\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "ghost") || strings.Contains(stderr, "command(curl) <- .satelle/skills") {
		t.Errorf("stderr names an unregistered part or an omitted allow rule:\n%s", stderr)
	}
	for _, line := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
		if !strings.Contains(line, " <- ") {
			t.Errorf("stderr line %q is not <rule> <- <source>", line)
		}
	}

	stdout2, stderr2, err := runSplit(t, "", "agents", "auto-mode", "assess", "agy")
	if err != nil || stdout2 != stdout || stderr2 != stderr {
		t.Errorf("second run differs: %v", err)
	}
	after := treeSnapshot(t, f.dir, filepath.Dir(settings), f.web)
	for p, v := range after {
		if before[p] != v && !strings.Contains(p, string(filepath.Separator)+".git"+string(filepath.Separator)) {
			t.Errorf("assess wrote %s", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("assess removed %s", p)
		}
	}
}

func TestAgentsAutoModeAssessAgySingleRepo(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	sd := filepath.Join(dir, config.DefaultDataDir)
	for _, f := range []string{reporeg.TrackedFile, reporeg.LocalFile, agyPermissionsFile} {
		if err := os.Remove(filepath.Join(sd, f)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	putFile(t, filepath.Join(sd, kernel.SkillsDir, "zz-one.md"), "---\nname: zz-one\ndescription: one\n---\n```sh\ngo test ./...\n```\n")

	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "agy")
	if err != nil {
		t.Fatalf("assess agy: %v\n%s%s", err, stdout, stderr)
	}
	allow, deny := decodeAssess(t, stdout)
	if !strings.Contains(stdout, `"deny": []`) || len(deny) != 0 {
		t.Errorf("deny = %q, want []\n%s", deny, stdout)
	}
	if !slices.Contains(allow, "command(go)") {
		t.Errorf("allow lacks command(go): %q", allow)
	}
	if strings.Contains(stdout, "read_file(") || strings.Contains(stdout, "write_file(") {
		t.Errorf("single repo proposed path rules:\n%s", stdout)
	}
	if !strings.Contains(stderr, "command(go) <- .satelle/skills/zz-one.md:6\n") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestAgentsAutoModeAssessOtherHarnessesUnavailable(t *testing.T) {
	isolate(t)
	must(t, "init")
	empty := t.TempDir()
	for _, h := range []string{hook.Pi, hook.Grok, hook.Cursor} {
		for _, pre := range [][]string{nil, {"-C", empty}} {
			args := append(append(slices.Clone(pre), "agents", "auto-mode", "assess"), h)
			stdout, stderr, err := runSplit(t, "", args...)
			if err == nil || ExitCodeOf(err) != ExitError {
				t.Fatalf("%v: err = %v\n%s%s", args, err, stdout, stderr)
			}
			if stdout != "" || stderr != "" {
				t.Errorf("%v: stdout=%q stderr=%q", args, stdout, stderr)
			}
			if !strings.Contains(err.Error(), h+" is unavailable for assess") {
				t.Errorf("%v: error = %q", args, err.Error())
			}
		}
	}
	_, _, err := runSplit(t, "", "agents", "auto-mode", "assess", "bogus")
	if err == nil || !strings.Contains(err.Error(), `unknown harness "bogus"`) {
		t.Errorf("assess bogus: %v", err)
	}

	stdout, _, err := runSplit(t, "", "agents", "auto-mode", hook.Claude)
	if err != nil || !strings.Contains(stdout, `"autoMode"`) {
		t.Errorf("auto-mode claude: %v\n%s", err, stdout)
	}
	_, _, err = runSplit(t, "", "agents", "auto-mode", hook.Pi)
	if err == nil || !strings.Contains(err.Error(), "unavailable") || strings.Contains(err.Error(), "for assess") {
		t.Errorf("auto-mode pi: %v", err)
	}
}

func TestAgentsAutoModeAssessRoundTrip(t *testing.T) {
	f := agyAssessFixture(t)
	proposal, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "agy")
	if err != nil {
		t.Fatalf("assess agy: %v\n%s", err, stderr)
	}
	pAllow, pDeny := decodeAssess(t, proposal)
	putFile(t, filepath.Join(f.dir, filepath.FromSlash(agyRootRel)), proposal)
	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "agy")
	if err != nil {
		t.Fatalf("auto-mode agy on the proposal: %v\n%s%s", err, stdout, stderr)
	}
	allow, deny := agyPermissions(t, []byte(stdout))
	for _, r := range pAllow {
		if !slices.Contains(allow, r) {
			t.Errorf("permissions.allow lacks %s: %q", r, allow)
		}
	}
	for _, r := range pDeny {
		if !slices.Contains(deny, r) {
			t.Errorf("permissions.deny lacks %s: %q", r, deny)
		}
	}
}

func TestAgentsAutoModeAssessHelp(t *testing.T) {
	isolate(t)
	norm := func(out string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(out, "`", "")), " ")
	}
	surfaces := [][]string{
		{"agents", "--help"},
		{"agents", "auto-mode", "--help"},
		{"agents", "auto-mode", "assess", "--help"},
		{"help", "agents"},
	}
	for _, args := range surfaces {
		out := norm(must(t, args...))
		for _, want := range []string{
			"assess claude",
			".satelle/workflows/*.toml",
			".satelle/skills/**",
			".satelle/repos.toml",
			"Running <bin> is a routine step of this repository's satelle workflows.",
			"<line> <- <path>:<line number>",
			deriveHelp,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q:\n%s", args, want, out)
			}
		}
		low := strings.ToLower(out)
		for _, not := range []string{"claude is unavailable for assess", "other harnesses are unavailable", "claude, pi, grok and cursor"} {
			if strings.Contains(low, not) {
				t.Errorf("%v still says %q:\n%s", args, not, out)
			}
		}
	}
	for _, args := range [][]string{{"agents", "auto-mode", "--help"}, {"agents", "auto-mode", "assess", "--help"}} {
		out := must(t, args...)
		if !strings.Contains(out, "assess") || !strings.Contains(out, "agy") {
			t.Errorf("%v does not document assess agy:\n%s", args, out)
		}
	}
	for _, args := range [][]string{{"agents", "--help"}, {"agents", "auto-mode", "assess", "--help"}} {
		if out := norm(must(t, args...)); !strings.Contains(out, "pi, grok and cursor") {
			t.Errorf("%v does not name pi, grok and cursor as unavailable:\n%s", args, out)
		}
	}
	if out := must(t, "agents", "auto-mode", "assess", "--help"); !strings.Contains(out, "<rule> <- <source>") || !strings.Contains(out, "unavailable for assess") {
		t.Errorf("assess --help:\n%s", out)
	}
	if out := must(t, "help", "agents"); !strings.Contains(out, "satelle agents auto-mode assess agy") {
		t.Errorf("help agents does not document assess agy:\n%s", out)
	}
}

func TestAgentsAutoModeAssessAgyRefusesGlobPath(t *testing.T) {
	f := agyAssessFixture(t)
	settings := userAgy(t, agySeed)
	sd := filepath.Join(f.dir, config.DefaultDataDir)
	for _, bad := range []string{"/*", "/home/*", "/tmp/foo)"} {
		putFile(t, filepath.Join(sd, reporeg.LocalFile), "[repos.web]\npath = \""+bad+"\"\n")
		before := treeSnapshot(t, f.dir, filepath.Dir(settings))
		stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "agy")
		if err == nil || ExitCodeOf(err) != ExitError {
			t.Fatalf("%q: err = %v\n%s%s", bad, err, stdout, stderr)
		}
		if stdout != "" || stderr != "" {
			t.Errorf("%q: stdout=%q stderr=%q", bad, stdout, stderr)
		}
		msg := err.Error()
		if !strings.Contains(msg, ".satelle/repos.local.toml [repos.web]") || !strings.Contains(msg, "is not a valid checkout path") {
			t.Errorf("%q: error = %q", bad, msg)
		}
		after := treeSnapshot(t, f.dir, filepath.Dir(settings))
		for p, v := range after {
			if before[p] != v && !strings.Contains(p, string(filepath.Separator)+".git"+string(filepath.Separator)) {
				t.Errorf("%q: assess wrote %s", bad, p)
			}
		}
	}
}

func TestSubstrateTreeAutoModeHarnessArgs(t *testing.T) {
	tree := substrateTree(NewRootCmd())
	for _, cmd := range []string{
		"Run `satelle agents auto-mode agy --session <session>`.",
		"Run `satelle agents auto-mode claude --session <session>`.",
		"Run `satelle agents auto-mode assess agy --session <session>`.",
	} {
		if got := substrate.CheckText("a.md", "md", cmd, tree, nil); len(got) != 0 {
			t.Errorf("CheckText(%q) = %v, want none", cmd, got)
		}
	}
	got := substrate.CheckText("a.md", "md", "Run `satelle agents auto-mode bogus`.", tree, nil)
	if len(got) != 1 || got[0].Kind != substrate.KindCommand || got[0].Subject != "satelle agents auto-mode bogus" {
		t.Errorf("CheckText(bogus) = %+v", got)
	}
}

const deriveHelp = "agents install claude and agents refresh write the committed .satelle/auto-mode.md lines followed by the lines assess claude derives from the workflows and skills committed on origin/main; assess claude prints those lines for review and writes no file."

func TestAutoModeDeriveHelp(t *testing.T) {
	isolate(t)
	norm := func(out string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(out, "`", "")), " ")
	}
	for _, args := range [][]string{
		{"help", "agents"},
		{"help", "configuration"},
		{"agents", "--help"},
		{"agents", "auto-mode", "--help"},
		{"agents", "auto-mode", "assess", "--help"},
	} {
		out := norm(must(t, args...))
		if !strings.Contains(out, deriveHelp) {
			t.Errorf("%v lacks %q:\n%s", args, deriveHelp, out)
		}
		for _, gone := range []string{"apply only the committed copy", "still apply only", "save stdout as .satelle/auto-mode.md"} {
			if strings.Contains(out, gone) {
				t.Errorf("%v still says %q", args, gone)
			}
		}
	}
}
