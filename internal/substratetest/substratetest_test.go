package substratetest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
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
