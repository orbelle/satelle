package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/shq"
)

type sharedMapFixture struct {
	ctl, wt1, wt2 string
	first         string
}

func lockSatelleToml(t *testing.T, dir string) {
	t.Helper()
	p := filepath.Join(dir, ".satelle", "satelle.toml")
	orig := readFileString(t, p)
	writeFile(t, p, strings.Replace(orig, `locked_paths = ["locked/**"]`, `locked_paths = ["locked/**", ".satelle/satelle.toml"]`, 1))
}

func newSharedMapFixture(t *testing.T, lock bool) sharedMapFixture {
	t.Helper()
	ctl := repoControl(t, "", "s-1")
	if lock {
		lockSatelleToml(t, ctl)
	}
	first := checkoutWith(t, "git@github.com:o/r.git")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", first, "--session", "s-1")
	if err := os.Remove(filepath.Join(ctl, ".satelle", "repos.local.toml")); err != nil {
		t.Fatal(err)
	}
	commitSatelle(t, ctl)
	base := canonical(t.TempDir())
	wt1, wt2 := filepath.Join(base, "wt1"), filepath.Join(base, "wt2")
	gittest.Git(t, ctl, "worktree", "add", "-q", wt1, "-b", "wt1")
	gittest.Git(t, ctl, "worktree", "add", "-q", wt2, "-b", "wt2")
	seatStoryAt(t, wt1, "s-9", "st-build")
	return sharedMapFixture{ctl: ctl, wt1: wt1, wt2: wt2, first: first}
}

func seatStoryAt(t *testing.T, dir, session, state string) {
	t.Helper()
	id := createID(t, "story", "create", "--title", "seat at "+filepath.Base(dir), "--workflow", "planned")
	must(t, "story", "set", id, "--status", "st-plan")
	if state == "st-build" {
		must(t, "story", "set", id, "--status", "st-build")
	}
	must(t, "-C", dir, "story", "seat", id, "--session", session)
}

func mapAt(t *testing.T, dir string) map[string]string {
	t.Helper()
	var local struct{ Repos map[string]map[string]string }
	p := filepath.Join(dir, ".satelle", "repos.local.toml")
	if _, err := os.Lstat(p); os.IsNotExist(err) {
		return nil
	}
	if _, err := toml.DecodeFile(p, &local); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for n, l := range local.Repos {
		out[n] = l["path"]
	}
	return out
}

func snapEntry(t *testing.T, p string) string {
	t.Helper()
	fi, err := os.Lstat(p)
	switch {
	case os.IsNotExist(err):
		return "absent"
	case err != nil:
		t.Fatal(err)
	case fi.Mode()&os.ModeSymlink != 0:
		target, _ := os.Readlink(p)
		return "link:" + target
	case fi.IsDir():
		return "dir"
	}
	return "file:" + readFileString(t, p)
}

func snapMaps(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, d := range dirs {
		for _, f := range []string{"repos.toml", "repos.local.toml", ".gitignore"} {
			p := filepath.Join(d, ".satelle", f)
			out[p] = snapEntry(t, p)
		}
	}
	return out
}

func sameSnap(t *testing.T, name string, before, after map[string]string) {
	t.Helper()
	for p, b := range before {
		if after[p] != b {
			t.Errorf("%s: %s changed: %q -> %q", name, p, b, after[p])
		}
	}
}

func TestRepoAddInLinkedWorktreeSharesMap(t *testing.T) {
	f := newSharedMapFixture(t, false)
	co := checkoutWith(t, "git@github.com:o/r.git")
	out := must(t, "-C", f.wt1, "repo", "add", "r", "--path", co, "--session", "s-9")
	shared := filepath.Join(f.ctl, ".satelle", "repos.local.toml")
	if !strings.Contains(out, "mapped r to "+co+" in "+shared) || !strings.Contains(out, "shared by every worktree") {
		t.Errorf("add output:\n%s", out)
	}
	if got := mapAt(t, f.ctl)["r"]; got != co {
		t.Errorf("the main checkout's map holds r = %q, want %q", got, co)
	}
	if _, err := os.Lstat(filepath.Join(f.wt1, ".satelle", "repos.local.toml")); !os.IsNotExist(err) {
		t.Errorf("the worktree wrote its own repos.local.toml: %v", err)
	}
	for _, dir := range []string{f.ctl, f.wt1, f.wt2} {
		if r := repoList(t, "-C", dir)["r"]; r.Local.Path != co || r.State != "ok" {
			t.Errorf("repo list at %s: r = %+v", dir, r)
		}
	}
	repos, _, _, _ := doctorRepos(t, "-C", f.wt2)
	for _, is := range repos {
		if strings.HasPrefix(is.Problem, "r: ") {
			t.Errorf("doctor at another worktree reports r: %+v", is)
		}
	}
}

func TestStaleWorktreeRepoMapIsIgnoredAndNamed(t *testing.T) {
	f := newSharedMapFixture(t, false)
	co := checkoutWith(t, "git@github.com:o/r.git")
	must(t, "-C", f.wt1, "repo", "add", "r", "--path", co, "--session", "s-9")
	stale := checkoutWith(t, "git@github.com:o/r.git")
	own := filepath.Join(f.wt2, ".satelle", "repos.local.toml")
	writeFile(t, own, "[repos.r]\npath = \""+stale+"\"\n")
	if r := repoList(t, "-C", f.wt2)["r"]; r.Local.Path != co {
		t.Errorf("repo list at wt2 read %q, want the shared %q", r.Local.Path, co)
	}
	shared := filepath.Join(f.ctl, ".satelle", "repos.local.toml")
	repos, _, _, _ := doctorRepos(t, "-C", f.wt2)
	found := false
	for _, is := range repos {
		if strings.Contains(is.Problem, "stale copy") {
			found = true
			if !strings.Contains(is.Problem, shared) || is.Fix != "rm "+shq.Quote(own) {
				t.Errorf("stale-copy issue: %+v", is)
			}
		}
	}
	if !found {
		t.Errorf("doctor at wt2 does not name the stale copy: %+v", repos)
	}
	repos, _, _, _ = doctorRepos(t, "-C", f.ctl)
	for _, is := range repos {
		if strings.Contains(is.Problem, "stale copy") {
			t.Errorf("doctor at the main checkout names a stale copy: %+v", is)
		}
	}
	seatStoryAt(t, f.wt2, "s-8", "st-build")
	if out := must(t, "-C", f.wt2, "repo", "add", "r", "--path", co, "--session", "s-8"); !strings.Contains(out, "note: "+own+" is a stale copy satelle never reads; rm "+shq.Quote(own)) {
		t.Errorf("add at wt2 does not name the stale copy:\n%s", out)
	}
}

func TestRepoAddInLinkedWorktreeRefusals(t *testing.T) {
	f := newSharedMapFixture(t, false)
	co := checkoutWith(t, "git@github.com:o/r.git")
	seatStoryAt(t, f.wt1, "s-3", "st-plan")
	shared := filepath.Join(f.ctl, ".satelle", "repos.local.toml")
	own := filepath.Join(f.wt1, ".satelle", "repos.local.toml")
	settings := filepath.Join(f.wt1, ".satelle", "satelle.toml")
	origSettings := readFileString(t, settings)
	notes := filepath.Join(f.wt1, "notes.toml")
	writeFile(t, notes, "# notes\n")
	lock := func() {
		writeFile(t, settings, strings.Replace(origSettings, `locked_paths = ["locked/**"]`, `locked_paths = ["locked/**", ".satelle/repos.local.toml"]`, 1))
	}
	reset := func() {
		for _, p := range []string{shared, own} {
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
		}
		writeFile(t, settings, origSettings)
	}
	for _, c := range []struct {
		name    string
		session []string
		setup   func()
		want    []string
	}{
		{"shared map is a symlink", []string{"--session", "s-9"}, func() {
			writeFile(t, filepath.Join(f.ctl, "theirs.toml"), "# theirs\n")
			if err := os.Symlink(filepath.Join(f.ctl, "theirs.toml"), shared); err != nil {
				t.Fatal(err)
			}
		}, []string{"is not a regular file"}},
		{"shared map is a directory", []string{"--session", "s-9"}, func() {
			if err := os.Mkdir(shared, 0o755); err != nil {
				t.Fatal(err)
			}
		}, []string{"is not a regular file"}},
		{"attachments-only seat", []string{"--session", "s-3"}, nil, []string{"produces an attachment"}},
		{"locked path", []string{"--session", "s-9"}, lock, []string{"locked path"}},
		{"no session", nil, nil, []string{"no session id"}},
		{"exempt path without a seat", []string{"--session", "s-2"}, func() {
			writeFile(t, settings, strings.Replace(origSettings, `edit_exempt_paths = ["notes/**"]`, `edit_exempt_paths = ["notes/**", ".satelle/repos.local.toml"]`, 1))
		}, []string{"Seat one with"}},
		{"own copy symlinked into the tree, locked", []string{"--session", "s-9"}, func() {
			lock()
			if err := os.Symlink(notes, own); err != nil {
				t.Fatal(err)
			}
		}, []string{"is not a regular file", "rm " + shq.Quote(own)}},
		{"own copy symlinked into the tree", []string{"--session", "s-9"}, func() {
			if err := os.Symlink(notes, own); err != nil {
				t.Fatal(err)
			}
		}, []string{"is not a regular file", "rm " + shq.Quote(own)}},
		{"own copy is a directory", []string{"--session", "s-9"}, func() {
			if err := os.Mkdir(own, 0o755); err != nil {
				t.Fatal(err)
			}
		}, []string{"is not a regular file"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			reset()
			if c.setup != nil {
				c.setup()
			}
			before := snapMaps(t, f.ctl, f.wt1)
			theirs := readFileString(t, filepath.Join(f.ctl, "theirs.toml"))
			_, err := run(t, "", append([]string{"-C", f.wt1, "repo", "add", "r", "--path", co}, c.session...)...)
			if err == nil {
				t.Fatal("repo add was not refused")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal %q lacks %q", err, w)
				}
			}
			sameSnap(t, c.name, before, snapMaps(t, f.ctl, f.wt1))
			if readFileString(t, notes) != "# notes\n" || readFileString(t, filepath.Join(f.ctl, "theirs.toml")) != theirs {
				t.Error("a symlink target changed")
			}
		})
	}
	reset()
}

func rewriteFakeRegistry(t *testing.T, wt string) (fakerepo string) {
	t.Helper()
	fakerepo = canonical(t.TempDir())
	g := filepath.Join(fakerepo, ".git", "worktrees", filepath.Base(wt))
	if err := os.MkdirAll(g, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(fakerepo, ".satelle"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(g, "commondir"), "../..\n")
	writeFile(t, filepath.Join(g, "gitdir"), filepath.Join(wt, ".git")+"\n")
	writeFile(t, filepath.Join(fakerepo, ".satelle", "repos.local.toml"), "[repos.r]\npath = \"/fake/checkout\"\n")
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+g+"\n")
	return fakerepo
}

func TestRepoAddRedirectedWorktreeWritesNoOtherRepo(t *testing.T) {
	t.Run("foreign gitdir", func(t *testing.T) {
		f := newSharedMapFixture(t, false)
		co := checkoutWith(t, "git@github.com:o/r.git")
		other := checkoutWith(t, "")
		if err := os.MkdirAll(filepath.Join(other, ".satelle"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(other, ".satelle", "repos.local.toml"), "[repos.r]\npath = \"/other/checkout\"\n")
		fake := canonical(t.TempDir())
		writeFile(t, filepath.Join(fake, "commondir"), filepath.Join(other, ".git")+"\n")
		writeFile(t, filepath.Join(fake, "gitdir"), filepath.Join(f.wt1, ".git")+"\n")
		writeFile(t, filepath.Join(f.wt1, ".git"), "gitdir: "+fake+"\n")
		before := snapMaps(t, f.ctl, other)
		_, _ = run(t, "", "-C", f.wt1, "repo", "add", "r", "--path", co, "--session", "s-9")
		sameSnap(t, "foreign gitdir", before, snapMaps(t, f.ctl, other))
	})
	t.Run("symlinked worktree .satelle", func(t *testing.T) {
		f := newSharedMapFixture(t, false)
		co := checkoutWith(t, "git@github.com:o/r.git")
		own := filepath.Join(f.wt1, ".satelle")
		elsewhere := filepath.Join(f.wt1, "elsewhere")
		if err := os.Rename(own, elsewhere); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, own); err != nil {
			t.Fatal(err)
		}
		before := snapMaps(t, f.ctl)
		_, _ = run(t, "", "-C", f.wt1, "repo", "add", "r", "--path", co, "--session", "s-9")
		sameSnap(t, "symlinked .satelle", before, snapMaps(t, f.ctl))
	})
}

func TestRepoAddGitDirOverrideWritesNoOtherRepo(t *testing.T) {
	f := newSharedMapFixture(t, false)
	co := checkoutWith(t, "git@github.com:o/r.git")
	realGitDir := filepath.Join(f.ctl, ".git", "worktrees", "wt1")
	fakerepo := rewriteFakeRegistry(t, f.wt1)
	before := snapMaps(t, f.ctl, fakerepo)
	t.Setenv("GIT_DIR", realGitDir)
	_, _ = run(t, "", "-C", f.wt1, "repo", "add", "r", "--path", co, "--session", "s-9")
	sameSnap(t, "GIT_DIR override", before, snapMaps(t, f.ctl, fakerepo))
	if r := repoList(t, "-C", f.wt1)["r"]; r.Local.Path == "/fake/checkout" {
		t.Errorf("repo list at wt1 read the fake repository's map: %+v", r)
	}
	if m := mapAt(t, f.wt1); m != nil && m["r"] != co {
		t.Errorf("wt1's own map: %v", m)
	}
	os.Unsetenv("GIT_DIR")
	before = snapMaps(t, f.ctl, fakerepo)
	if _, err := run(t, "", "-C", f.wt1, "repo", "add", "r", "--path", co, "--session", "s-9"); err == nil {
		t.Error("repo add with the rewritten gitfile and no GIT_DIR was not refused")
	}
	sameSnap(t, "rewritten gitfile", before, snapMaps(t, f.ctl, fakerepo))
}

func validateRepoWarnings(t *testing.T, dir string) []string {
	t.Helper()
	var doc struct {
		Valid        bool     `json:"valid"`
		RepoWarnings []string `json:"repo_warnings"`
	}
	if err := json.Unmarshal([]byte(must(t, "-C", dir, "validate", "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Valid {
		t.Errorf("validate at %s: not valid", dir)
	}
	return doc.RepoWarnings
}

func assertUndeclaredKept(t *testing.T, dir, session, name string) {
	t.Helper()
	must(t, "-C", dir, "validate")
	warns := strings.Join(validateRepoWarnings(t, dir), "\n")
	if !strings.Contains(warns, "repos."+name) || !strings.Contains(warns, "satelle repo add "+name+" --origin") || !strings.Contains(warns, "satelle repo remove "+name+" --session") {
		t.Errorf("validate at %s: repo_warnings %q", dir, warns)
	}
	deny, reason := hookGate(t, dir, session, "Edit", ".satelle/satelle.toml", "")
	if !deny || strings.Contains(reason, "configuration is invalid") || !strings.Contains(reason, "locked") {
		t.Errorf("hook gate at %s: deny %v, reason %q", dir, deny, reason)
	}
	if _, ok := repoList(t, "-C", dir)[name]; ok {
		t.Errorf("repo list at %s shows the undeclared %s", dir, name)
	}
	repos, rep, _, _ := doctorRepos(t, "-C", dir)
	for _, is := range repos {
		if strings.Contains(is.Problem, "repos."+name) {
			t.Errorf("doctor at %s reports %s as an issue: %+v", dir, name, is)
		}
	}
	noted := false
	for _, n := range rep.Notes {
		noted = noted || (strings.Contains(n, "repos."+name) && strings.Contains(n, "satelle repo add "+name+" --origin") && strings.Contains(n, "satelle repo remove "+name+" --session"))
	}
	if !noted {
		t.Errorf("doctor at %s does not note %s: %v", dir, name, rep.Notes)
	}
}

func TestUndeclaredMapNameKeepsGate(t *testing.T) {
	for _, c := range []string{"no worktree ever", "worktree removed", "worktrees registry deleted"} {
		t.Run(c, func(t *testing.T) {
			ctl := repoControl(t, "", "s-1")
			lockSatelleToml(t, ctl)
			n2 := checkoutWith(t, "")
			writeFile(t, filepath.Join(ctl, ".satelle", "repos.local.toml"), "[repos.n2]\npath = \""+n2+"\"\n")
			if c != "no worktree ever" {
				commitSatelle(t, ctl)
				wt := filepath.Join(canonical(t.TempDir()), "wt")
				gittest.Git(t, ctl, "worktree", "add", "-q", wt, "-b", "gone")
				gittest.Git(t, ctl, "worktree", "remove", "--force", wt)
			}
			if c == "worktrees registry deleted" {
				if err := os.RemoveAll(filepath.Join(ctl, ".git", "worktrees")); err != nil {
					t.Fatal(err)
				}
			}
			assertUndeclaredKept(t, ctl, "s-1", "n2")
			co := checkoutWith(t, "git@github.com:o/r.git")
			must(t, "-C", ctl, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
			if m := mapAt(t, ctl); m["n2"] != n2 || m["r"] != co {
				t.Errorf("map after repo add: %v", m)
			}
		})
	}
}

func TestSharedMapUndeclaredNameKeepsGate(t *testing.T) {
	f := newSharedMapFixture(t, true)
	co2 := checkoutWith(t, "git@github.com:o/n2.git")
	must(t, "-C", f.wt1, "repo", "add", "n2", "--origin", "https://github.com/o/n2", "--path", co2, "--session", "s-9")
	if mapAt(t, f.ctl)["n2"] != co2 {
		t.Fatalf("the shared map lacks n2: %v", mapAt(t, f.ctl))
	}
	seatStoryAt(t, f.wt2, "s-8", "st-build")
	assertUndeclaredKept(t, f.wt2, "s-8", "n2")
	assertUndeclaredKept(t, f.ctl, "s-1", "n2")
	if warns := validateRepoWarnings(t, f.wt1); len(warns) != 0 {
		t.Errorf("validate at wt1, which declares n2, warns %q", warns)
	}
	co := checkoutWith(t, "git@github.com:o/r.git")
	must(t, "-C", f.wt2, "repo", "add", "r", "--path", co, "--session", "s-8")
	if m := mapAt(t, f.ctl); m["n2"] != co2 || m["r"] != co {
		t.Errorf("the shared map after repo add at wt2: %v", m)
	}
	gittest.Git(t, f.ctl, "worktree", "remove", "--force", f.wt1)
	gittest.Git(t, f.ctl, "worktree", "remove", "--force", f.wt2)
	if err := os.RemoveAll(filepath.Join(f.ctl, ".git", "worktrees")); err != nil {
		t.Fatal(err)
	}
	must(t, "-C", f.ctl, "validate")
	if deny, reason := hookGate(t, f.ctl, "s-1", "Edit", ".satelle/satelle.toml", ""); !deny || strings.Contains(reason, "configuration is invalid") {
		t.Errorf("hook gate at the main checkout after the worktrees went: deny %v, reason %q", deny, reason)
	}
}
