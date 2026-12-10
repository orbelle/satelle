package substratetest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestMain(m *testing.M) { os.Exit(gittest.Main(m)) }

type recorder struct {
	testing.TB
	skipped, fatal string
}

func (r *recorder) Helper() {}

func (r *recorder) Skip(args ...any) { r.skipped = fmt.Sprint(args...) }

func (r *recorder) Fatal(args ...any) { r.fatal = fmt.Sprint(args...) }

func (r *recorder) Fatalf(format string, args ...any) { r.fatal = fmt.Sprintf(format, args...) }

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolve(t *testing.T) {
	module := realTemp(t)
	set := realTemp(t)
	link := filepath.Join(realTemp(t), "link")
	if err := os.Symlink(set, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, env, dir, skip, err string
	}{
		{name: "set absolute", env: set, dir: set},
		{name: "set symlink", env: link, dir: set},
		{name: "set relative", env: "rel/sub", err: Env + " must be an absolute path"},
		{name: "set missing", env: filepath.Join(set, "nope"), err: "is not a directory"},
		{name: "unset and absent", skip: Env},
	} {
		dir, skip, err := resolve(c.env, module)
		if dir != c.dir || !strings.Contains(skip, c.skip) || (c.skip == "") != (skip == "") {
			t.Errorf("%s: dir %q skip %q, want dir %q skip holding %q", c.name, dir, skip, c.dir, c.skip)
		}
		if (c.err == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: err %v, want one holding %q", c.name, err, c.err)
		}
	}
	for _, c := range []string{"*", "?", "["} {
		env := filepath.Join(set, "sub"+c+"x")
		if err := os.Mkdir(env, 0o755); err != nil {
			t.Fatal(err)
		}
		dir, skip, err := resolve(env, module)
		if dir != "" || skip != "" || err == nil || !strings.Contains(err.Error(), Env) || !strings.Contains(err.Error(), fmt.Sprintf("%q", c[0])) {
			t.Errorf("glob character %s: dir %q skip %q err %v, want an error naming %s and the character", c, dir, skip, err, Env)
		}
		via := filepath.Join(realTemp(t), "plain")
		if err := os.Symlink(env, via); err != nil {
			t.Fatal(err)
		}
		if dir, _, err := resolve(via, module); dir != "" || err == nil || !strings.Contains(err.Error(), Env) || !strings.Contains(err.Error(), fmt.Sprintf("%q", c[0])) {
			t.Errorf("glob character %s behind a symlink: dir %q err %v, want an error naming %s and the character", c, dir, err, Env)
		}
	}
	if err := os.Mkdir(filepath.Join(module, ".satelle"), 0o755); err != nil {
		t.Fatal(err)
	}
	if dir, skip, err := resolve("", module); dir != filepath.Join(module, ".satelle") || skip != "" || err != nil {
		t.Errorf("unset with the module's .satelle: dir %q skip %q err %v", dir, skip, err)
	}
}

func TestRootWalksThroughASymlink(t *testing.T) {
	set := realTemp(t)
	write(t, filepath.Join(set, "skills", "a.md"), "a\n")
	link := filepath.Join(realTemp(t), "satelle")
	if err := os.Symlink(set, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv(Env, link)
	var seen []string
	err := filepath.WalkDir(Root(t), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			seen = append(seen, Rel(t, p))
		}
		return err
	})
	if err != nil || !slices.Equal(seen, []string{".satelle/skills/a.md"}) {
		t.Errorf("walk from Root: %v %v", seen, err)
	}
}

func TestPathAndRel(t *testing.T) {
	root := filepath.Join(realTemp(t), "satelle")
	write(t, filepath.Join(root, "skills", "a.md"), "a\n")
	t.Setenv(Env, root)
	if got := Path(t, ".satelle/skills/a.md"); got != filepath.Join(root, "skills", "a.md") {
		t.Errorf("Path of a substrate file = %q", got)
	}
	if got := Path(t, ".satelle"); got != root {
		t.Errorf("Path of .satelle = %q, want %q", got, root)
	}
	if got := Path(t, "internal/x.go"); got != filepath.Join(ModuleRoot(t), "internal", "x.go") {
		t.Errorf("Path of a repo file = %q", got)
	}
	if got := Rel(t, filepath.Join(root, "skills", "a.md")); got != ".satelle/skills/a.md" {
		t.Errorf("Rel = %q, want .satelle/skills/a.md", got)
	}
	if got := Named(t, "satelle/skills/a.md"); got != ".satelle/skills/a.md" {
		t.Errorf("Named = %q, want .satelle/skills/a.md", got)
	}
	for glob, want := range map[string]string{".satelle/**/*.md": "satelle/**/*.md", ".satelle": "satelle", "**/testdata/**": "**/testdata/**", ".satellex/*": ".satellex/*"} {
		if got := Pattern(t, glob); got != want {
			t.Errorf("Pattern(%q) = %q, want %q", glob, got, want)
		}
	}
	r := &recorder{TB: t}
	Rel(r, filepath.Join(realTemp(t), "elsewhere.md"))
	if !strings.Contains(r.fatal, "is not under the substrate root") {
		t.Errorf("Rel outside the root: fatal %q", r.fatal)
	}
	for _, escape := range []string{".satelle/../../x", "../x", "/etc/passwd"} {
		r := &recorder{TB: t}
		if got := Path(r, escape); got != "" || !strings.Contains(r.fatal, "is not a path inside the repository") {
			t.Errorf("Path(%q) = %q, fatal %q, want a refusal", escape, got, r.fatal)
		}
	}
}

func TestFiles(t *testing.T) {
	walked := filepath.Join(realTemp(t), "satelle")
	write(t, filepath.Join(walked, "satelle.toml"), "x\n")
	write(t, filepath.Join(walked, "skills", "a.md"), "a\n")
	write(t, filepath.Join(walked, ".gitignore"), "runs/\nagents.local.toml\n")
	write(t, filepath.Join(walked, "agents.local.toml"), "x\n")
	write(t, filepath.Join(walked, "runs", "r", "attachments", "plan"), "x\n")
	t.Setenv(Env, walked)
	if got := Files(t); !slices.Equal(got, []string{".satelle/.gitignore", ".satelle/satelle.toml", ".satelle/skills/a.md"}) {
		t.Errorf("Files of a directory outside a work tree = %v, want its ignored runs and local config excluded", got)
	}

	repo := realTemp(t)
	gittest.Git(t, repo, "init", "-q")
	write(t, filepath.Join(repo, "Makefile"), "all:\n")
	write(t, filepath.Join(repo, ".env"), "K=v\n")
	write(t, filepath.Join(repo, "repos", "other.toml"), "x\n")
	gittest.Git(t, repo, "add", "Makefile", "repos/other.toml")
	sub := filepath.Join(repo, ".satelle", "repos", "satelle")
	write(t, filepath.Join(sub, ".gitignore"), "runs/\n")
	write(t, filepath.Join(sub, "satelle.toml"), "x\n")
	write(t, filepath.Join(sub, "runs", "r.json"), "{}\n")
	t.Setenv(Env, sub)
	if got := Files(t); !slices.Equal(got, []string{".satelle/.gitignore", ".satelle/satelle.toml"}) {
		t.Errorf("Files inside a git work tree = %v, want the ignored run excluded", got)
	}
}

func TestGlobKeepsTheRootLiteral(t *testing.T) {
	base := realTemp(t)
	meta := filepath.Join(base, "sub[x]*?")
	write(t, filepath.Join(meta, "workflows", "a.toml"), "x\n")
	t.Setenv(Env, meta)
	if r := (&recorder{TB: t}); Glob(r, ".satelle/workflows/*.toml") != nil || !strings.Contains(r.fatal, Env) {
		t.Errorf("Glob under a root holding glob characters: fatal %q, want a refusal naming %s", r.fatal, Env)
	}
	root := filepath.Join(base, "sub")
	write(t, filepath.Join(root, "workflows", "a.toml"), "x\n")
	write(t, filepath.Join(root, "workflows", "b.md"), "x\n")
	write(t, filepath.Join(base, "subx", "workflows", "c.toml"), "x\n")
	t.Setenv(Env, root)
	if got := Glob(t, ".satelle/workflows/*.toml"); !slices.Equal(got, []string{filepath.Join(root, "workflows", "a.toml")}) {
		t.Errorf("Glob under the root = %v", got)
	}
	write(t, filepath.Join(root, "remotes", "p", "remote.toml"), "x\n")
	if got := Glob(t, ".satelle/remotes/*/remote.toml"); !slices.Equal(got, []string{filepath.Join(root, "remotes", "p", "remote.toml")}) {
		t.Errorf("Glob across a directory segment = %v", got)
	}
	for _, bad := range []string{"workflows/*.toml", ".satelle/../x/*", ".satelle/["} {
		r := &recorder{TB: t}
		if got := Glob(r, bad); got != nil || r.fatal == "" {
			t.Errorf("Glob(%q) = %v, fatal %q, want a refusal", bad, got, r.fatal)
		}
	}
}

func TestAbsentSubstrateSkipsNamingTheEnv(t *testing.T) {
	module := realTemp(t)
	write(t, filepath.Join(module, "go.mod"), "module x\n")
	t.Chdir(module)
	t.Setenv(Env, "")
	for name, call := range map[string]func(testing.TB){
		"Root":  func(tb testing.TB) { Root(tb) },
		"Files": func(tb testing.TB) { Files(tb) },
		"Glob":  func(tb testing.TB) { Glob(tb, ".satelle/workflows/*.toml") },
		"Rel":   func(tb testing.TB) { Rel(tb, filepath.Join(module, "x")) },
		"Path":  func(tb testing.TB) { Path(tb, ".satelle/skills/a.md") },
	} {
		r := &recorder{TB: t}
		call(r)
		if !strings.Contains(r.skipped, Env) || r.fatal != "" {
			t.Errorf("%s: skipped %q fatal %q, want a skip naming %s", name, r.skipped, r.fatal, Env)
		}
	}
	r := &recorder{TB: t}
	if got := Path(r, "internal/x.go"); got != filepath.Join(module, "internal", "x.go") || r.skipped != "" {
		t.Errorf("Path of a repo file: %q skipped %q", got, r.skipped)
	}
}

func TestPartFallsBackToControlSharedSubstrate(t *testing.T) {
	ctrl := realTemp(t)
	shared := filepath.Join(ctrl, ".satelle")
	part := filepath.Join(shared, "repos", "x")

	write(t, filepath.Join(shared, "repos.toml"), "[repos.x]\npath = \"x\"\n")
	write(t, filepath.Join(shared, "satelle.toml"), "version = 1\n")
	write(t, filepath.Join(shared, "constitution.md"), "shared constitution\n")
	write(t, filepath.Join(shared, "principles", "shared-p.md"), "---\nname: shared-p\ntype: principle\ndescription: shared principle\n---\nshared principle\n")
	write(t, filepath.Join(shared, "principles", "both-p.md"), "---\nname: both-p\ntype: principle\ndescription: shared both-p\n---\nshared both-p\n")
	write(t, filepath.Join(shared, "skills", "shared-s.md"), "---\nname: shared-s\ntype: skill\ndescription: shared skill\n---\nuses skills/shared-dir/SKILL.md\n")
	write(t, filepath.Join(shared, "skills", "shared-dir", "SKILL.md"), "---\nname: shared-dir\ntype: skill\ndescription: shared dir skill\n---\n```sh\nscripts/run.sh\n```\n")
	runSh := filepath.Join(shared, "skills", "shared-dir", "scripts", "run.sh")
	write(t, runSh, "#!/bin/sh\necho ok\n")
	if err := os.Chmod(runSh, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(shared, "skills", "shared-pack", "SKILL.md"), "---\nname: shared-pack\ntype: skill\ndescription: shared pack\n---\npack\n")
	write(t, filepath.Join(shared, "skills", "shared-pack", "pack.toml"), "name = \"shared-pack\"\nskills = [\"shared-s\"]\n")
	write(t, filepath.Join(shared, "skills", "inject-only.md"), "---\nname: inject-only\ntype: skill\ndescription: inject only\n---\ninject\n")
	write(t, filepath.Join(shared, "skills", "both-s.md"), "---\nname: both-s\ntype: skill\ndescription: shared both-s\n---\nshared both-s\n")
	write(t, filepath.Join(shared, "skills", "factory-only.md"), "---\nname: factory-only\ntype: skill\ndescription: factory only\n---\nunreferenced\n")

	write(t, filepath.Join(part, "satelle.toml"), "[hook]\ninject = [\".satelle/skills/inject-only.md\"]\n")
	write(t, filepath.Join(part, "workflows", "w.toml"), "name = \"w\"\n\n[states.open]\nstart = true\n\n[states.done]\nterminal = true\n\n[gates.g]\nskill = \"shared-s\"\n\n[[transition]]\nfrom = [\"open\"]\nto = \"done\"\n")
	write(t, filepath.Join(part, "principles", "both-p.md"), "---\nname: both-p\ntype: principle\ndescription: part both-p\n---\npart both-p\n")
	write(t, filepath.Join(part, "skills", "both-s.md"), "---\nname: both-s\ntype: skill\ndescription: part both-s\n---\npart both-s\n")

	t.Setenv(Env, part)

	root := Root(t)
	if second := Root(t); second != root {
		t.Fatalf("Root(t) changed across calls: %q vs %q", root, second)
	}
	if got := filepath.Base(root); got != "x" {
		t.Fatalf("filepath.Base(Root(t)) = %q, want x", got)
	}

	mustRegularWithSubstr := func(rel, want string) string {
		t.Helper()
		p := Path(t, rel)
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatalf("Lstat(%s): %v", rel, err)
		}
		if !fi.Mode().IsRegular() {
			t.Fatalf("%s (%s) is not a regular file (mode %v)", rel, p, fi.Mode())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Fatalf("%s = %q, want substring %q", rel, string(b), want)
		}
		return p
	}

	mustRegularWithSubstr(".satelle/constitution.md", "shared constitution")
	mustRegularWithSubstr(".satelle/principles/shared-p.md", "shared principle")
	mustRegularWithSubstr(".satelle/principles/both-p.md", "part both-p")
	mustRegularWithSubstr(".satelle/skills/shared-s.md", "uses skills/shared-dir/SKILL.md")
	mustRegularWithSubstr(".satelle/skills/shared-dir/SKILL.md", "scripts/run.sh")
	runDst := mustRegularWithSubstr(".satelle/skills/shared-dir/scripts/run.sh", "echo ok")
	if fi, err := os.Stat(runDst); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("run.sh mode = %v err = %v, want executable", fi, err)
	}
	mustRegularWithSubstr(".satelle/skills/shared-pack/pack.toml", `skills = ["shared-s"]`)
	mustRegularWithSubstr(".satelle/skills/inject-only.md", "inject")
	mustRegularWithSubstr(".satelle/skills/both-s.md", "part both-s")

	skills, err := workflow.LoadSkills(filepath.Join(root, "skills"))
	if err != nil {
		t.Fatalf("LoadSkills: %v", err)
	}
	for _, want := range []string{"shared-s", "shared-dir", "shared-pack", "inject-only", "both-s"} {
		if _, ok := skills[want]; !ok {
			t.Errorf("LoadSkills missing %q", want)
		}
	}
	for _, unwanted := range []string{"factory-only", "missing"} {
		if _, ok := skills[unwanted]; ok {
			t.Errorf("LoadSkills unexpectedly holds %q", unwanted)
		}
	}

	packs, _, err := workflow.LoadPacks(filepath.Join(root, "skills"))
	if err != nil {
		t.Fatalf("LoadPacks: %v", err)
	}
	if _, ok := packs["shared-pack"]; !ok {
		t.Errorf("LoadPacks missing shared-pack")
	}

	files := Files(t)
	for _, want := range []string{".satelle/constitution.md", ".satelle/principles/shared-p.md", ".satelle/skills/shared-s.md"} {
		if !slices.Contains(files, want) {
			t.Errorf("Files(t) missing %q: %v", want, files)
		}
	}
	for _, unwanted := range []string{".satelle/skills/factory-only.md", ".satelle/skills/missing.md", ".satelle/principles/missing.md"} {
		if slices.Contains(files, unwanted) {
			t.Errorf("Files(t) unexpectedly holds %q", unwanted)
		}
	}

	if got := Glob(t, ".satelle/principles/*.md"); len(got) != 2 {
		t.Errorf("Glob principles = %v, want 2 files", got)
	}
	if got := Glob(t, ".satelle/skills/*.md"); len(got) != 3 {
		t.Errorf("Glob skills = %v, want 3 files (both-s, inject-only, shared-s)", got)
	}
	if got := Rel(t, filepath.Join(root, "skills", "shared-s.md")); got != ".satelle/skills/shared-s.md" {
		t.Errorf("Rel = %q, want .satelle/skills/shared-s.md", got)
	}
	if got := Named(t, "x/skills/shared-s.md"); got != ".satelle/skills/shared-s.md" {
		t.Errorf("Named = %q, want .satelle/skills/shared-s.md", got)
	}
	if got := Pattern(t, ".satelle/**/*.md"); got != "x/**/*.md" {
		t.Errorf("Pattern = %q, want x/**/*.md", got)
	}

	for _, absent := range []string{".satelle/skills/missing.md", ".satelle/principles/missing.md"} {
		if _, err := os.Stat(Path(t, absent)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Stat(%s) = %v, want fs.ErrNotExist", absent, err)
		}
	}
}

func TestPartRejectsTraversalAndSymlinkEscapes(t *testing.T) {
	outside := realTemp(t)
	outsideDir := filepath.Join(outside, "dir")
	write(t, filepath.Join(outside, "escape.md"), "SECRET\n")
	write(t, filepath.Join(outsideDir, "sentinel"), "keep\n")

	ctrl := realTemp(t)
	shared := filepath.Join(ctrl, ".satelle")
	part := filepath.Join(shared, "repos", "x")

	write(t, filepath.Join(shared, "repos.toml"), "[repos.x]\npath = \"x\"\n")
	write(t, filepath.Join(shared, "satelle.toml"), "version = 1\n")
	write(t, filepath.Join(shared, "outside.md"), "---\nname: outside\n---\nshared outside\n")
	write(t, filepath.Join(shared, "skills", "good.md"), "---\nname: good\ntype: skill\ndescription: good\n---\ngood\n")
	write(t, filepath.Join(shared, "skills", "sym-dir", "SKILL.md"), "---\nname: sym-dir\ntype: skill\ndescription: sym\n---\nsym\n")
	if err := os.Symlink(filepath.Join(outside, "escape.md"), filepath.Join(shared, "skills", "leak.md")); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(part, "satelle.toml"), "[hook]\ninject = [\".satelle/skills/..\", \".satelle/skills/.\", \"skills/../outside.md\", \".satelle/skills/good.md\"]\n")
	write(t, filepath.Join(part, "doctor.toml"), "[[check]]\nskill = \"../outside\"\n\n[[check]]\nskill = \"../../escape\"\n")
	write(t, filepath.Join(part, "workflows", "w.toml"), "name = \"w\"\n\n[states.open]\nstart = true\n\n[states.done]\nterminal = true\n\n[gates.g1]\nskill = \"../outside\"\n\n[gates.g2]\nskill = \"sym-dir\"\n\n[gates.g3]\nskill = \"leak\"\n\n[[transition]]\nfrom = [\"open\"]\nto = \"done\"\n")
	write(t, filepath.Join(part, "skills", "p", "pack.toml"), "name = \"p\"\nskills = [\"../outside\", \".\", \"..\"]\n")
	write(t, filepath.Join(part, "skills", "p", "SKILL.md"), "---\nname: p\ntype: skill\ndescription: p\n---\np\n")

	if err := os.MkdirAll(filepath.Join(part, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(part, "skills", "sym-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(part, "principles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "escape.md"), filepath.Join(part, "principles", "sym-p.md")); err != nil {
		t.Fatal(err)
	}

	t.Setenv(Env, part)
	root := Root(t)

	if _, err := os.Stat(Path(t, ".satelle/skills/good.md")); err != nil {
		t.Fatalf("valid skill good.md missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(outsideDir, "SKILL.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("symlinked part skill dir caused write outside TempDir: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "skills", "sym-dir")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("recreated symlink or materialized sym-dir unexpectedly: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "skills", "leak.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("copied escaping shared symlink leak.md: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "principles", "sym-p.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("recreated escaping principle symlink sym-p.md: %v", err)
	}
	if got := Path(t, ".satelle/skills/leak.md"); got != filepath.Join(root, "skills", "leak.md") {
		t.Fatalf("Path followed escaping symlink in shared: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(root), "outside.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("traversal wrote outside overlay root: %v", err)
	}
}

func TestOutsideFamilies(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(ModuleRoot(t), "internal", "kernel", "template", "skills", "satelle-judge-differs-from-performer-check.md"))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := string(b)
	want, err := OutsideFamilies(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	const table = "\ngrok grok'"
	if !strings.Contains(tmpl, table) {
		t.Fatalf("the template's FAMILIES table does not end with %q", table)
	}
	t.Run("a family added to the table", func(t *testing.T) {
		got, err := OutsideFamilies(strings.Replace(tmpl, table, "\ngrok grok\nfixturefam fixturefam'", 1))
		if err != nil || got != want {
			t.Fatalf("a copy whose FAMILIES adds a family does not match the template (err %v)", err)
		}
	})
	t.Run("a byte changed outside the table", func(t *testing.T) {
		const line = "set -uo pipefail\n"
		if !strings.Contains(tmpl, line) {
			t.Fatalf("the template has no %q line", line)
		}
		got, err := OutsideFamilies(strings.Replace(tmpl, line, "set -uo pipefail \n", 1))
		if err != nil || got == want {
			t.Fatalf("a copy that differs outside FAMILIES matches the template (err %v)", err)
		}
	})
	t.Run("no table", func(t *testing.T) {
		if _, err := OutsideFamilies(strings.Replace(tmpl, "FAMILIES='", "TABLE='", 1)); err == nil {
			t.Fatal("a body with no FAMILIES table gave no error")
		}
	})
	t.Run("two tables", func(t *testing.T) {
		if _, err := OutsideFamilies(tmpl + "\nFAMILIES='x x'\n"); err == nil {
			t.Fatal("a body with two FAMILIES tables gave no error")
		}
	})
	t.Run("no closing quote", func(t *testing.T) {
		if _, err := OutsideFamilies("FAMILIES='claude claude\n"); err == nil {
			t.Fatal("a FAMILIES table with no closing quote gave no error")
		}
	})
}
