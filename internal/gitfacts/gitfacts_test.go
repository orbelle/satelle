package gitfacts

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestFacts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644)
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "one")
	r := Repo{Dir: dir}
	head, err := r.Head()
	if err != nil || len(head) != 40 {
		t.Fatalf("head %q %v", head, err)
	}
	top, err := r.TopLevel()
	if err != nil {
		t.Fatalf("toplevel: %v", err)
	}
	if want, _ := filepath.EvalSymlinks(dir); top != want {
		t.Fatalf("toplevel %q want %q", top, want)
	}
	if dirty, _ := r.Dirty(); dirty {
		t.Fatal("clean tree reported dirty")
	}
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("2\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "d"), 0o755)
	os.WriteFile(filepath.Join(dir, "d", "b.go"), []byte("x"), 0o644)
	gittest.Git(t, dir, "add", "--", "d/b.go")
	os.MkdirAll(filepath.Join(dir, "u"), 0o755)
	os.WriteFile(filepath.Join(dir, "u", "scratch.txt"), []byte("s"), 0o644)
	os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), []byte("*.log\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "build.log"), []byte("l"), 0o644)
	paths, err := r.ChangedPaths(head)
	if err != nil || strings.Join(paths, ",") != "a.txt,d/b.go" {
		t.Fatalf("changed %v %v; want the modified and the staged file only", paths, err)
	}
	untracked, err := r.Untracked()
	if err != nil || strings.Join(untracked, ",") != "u/scratch.txt" {
		t.Fatalf("untracked %v %v; want the untracked file only", untracked, err)
	}
	diff, _ := r.Diff(head, []string{"a.txt"})
	if !strings.Contains(diff, "+2") {
		t.Fatalf("diff %q", diff)
	}
	if dirty, _ := r.Dirty(); !dirty {
		t.Fatal("dirty tree reported clean")
	}
}

func TestIsAncestor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	commit := func(name string) string {
		os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644)
		gittest.Git(t, dir, "add", ".")
		gittest.Git(t, dir, "commit", "-qm", name)
		h, _ := Repo{Dir: dir}.Head()
		return h
	}
	r := Repo{Dir: dir}
	root := commit("a")
	gittest.Git(t, dir, "checkout", "-q", "-b", "side")
	side := commit("s")
	gittest.Git(t, dir, "checkout", "-q", "main")
	gittest.Git(t, dir, "checkout", "-q", "-b", "feat")
	feat := commit("f")
	for _, c := range []struct {
		a, b string
		want bool
	}{{root, feat, true}, {feat, feat, true}, {side, feat, false}} {
		if got, err := r.IsAncestor(c.a, c.b); err != nil || got != c.want {
			t.Errorf("IsAncestor(%.7s, %.7s) = %v, %v; want %v", c.a, c.b, got, err, c.want)
		}
	}
	gittest.Git(t, dir, "rebase", "-q", "side")
	head, _ := r.Head()
	if in, err := r.IsAncestor(feat, head); err != nil || in {
		t.Errorf("the pre-rebase commit is in the rebased history: %v %v", in, err)
	}
	if _, err := r.IsAncestor(strings.Repeat("0", 40), head); err == nil {
		t.Error("an unknown commit is not an error")
	}
}

func TestBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "trunk")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
	r := Repo{Dir: dir}
	if b, err := r.Branch(); err != nil || b != "trunk" {
		t.Fatalf("on a branch: %q %v", b, err)
	}
	head, _ := r.Head()
	gittest.Git(t, dir, "checkout", "-q", "--detach", head)
	if b, err := r.Branch(); err != nil || b != "" {
		t.Fatalf("detached: %q %v", b, err)
	}
}

func TestBranchCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
	r := Repo{Dir: dir}
	head, _ := r.Head()
	if oid, ok, err := r.BranchCommit("main"); err != nil || !ok || oid != head {
		t.Fatalf("present branch: %q %v %v; want %s", oid, ok, err, head)
	}
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/trunk", head)
	if oid, ok, err := r.BranchCommit("trunk"); err != nil || ok || oid != "" {
		t.Fatalf("absent branch: %q %v %v; want absent, never the remote-tracking ref", oid, ok, err)
	}
	if _, _, err := (Repo{Dir: t.TempDir()}).BranchCommit("main"); err == nil {
		t.Fatal("outside a repository: want an error")
	}
}

func TestCleanTreeDiffEqualsDiffBetweenHead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644)
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "one")
	r := Repo{Dir: dir}
	base, _ := r.Head()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("2\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "d"), 0o755)
	os.WriteFile(filepath.Join(dir, "d", "b.go"), []byte("package d\n"), 0o644)
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "two")
	head, _ := r.Head()
	for _, paths := range [][]string{nil, {"d/b.go"}} {
		tree, err := r.Diff(base, paths)
		if err != nil {
			t.Fatal(err)
		}
		between, err := r.DiffBetween(base, head, paths)
		if err != nil {
			t.Fatal(err)
		}
		if tree == "" || tree != between {
			t.Fatalf("paths %v: tree diff\n%s\n!= diff between base and HEAD\n%s", paths, tree, between)
		}
	}
}

func diffRepo(t *testing.T, cfg ...string) (r Repo, base, head string) {
	t.Helper()
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	for i := 0; i+1 < len(cfg); i += 2 {
		gittest.Git(t, dir, "config", cfg[i], cfg[i+1])
	}
	r = Repo{Dir: dir}
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\nb\nc\na\nb\nc\n"), 0o644)
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "base")
	base, _ = r.Head()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("c\nb\na\nb\nc\na\n"), 0o644)
	gittest.Git(t, dir, "commit", "-qam", "head")
	head, _ = r.Head()
	return r, base, head
}

func TestDiffTextIgnoresTheUsersDiffConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	plain, pb, ph := diffRepo(t, "diff.algorithm", "myers")
	want, err := plain.DiffBetween(pb, ph, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(want, "--- a/a.txt\n+++ b/a.txt\n") {
		t.Fatalf("plain diff has no a/ b/ prefixes:\n%s", want)
	}
	for _, cfg := range [][]string{
		{"diff.mnemonicPrefix", "true"},
		{"diff.noprefix", "true"},
		{"diff.srcPrefix", "x/", "diff.dstPrefix", "y/"},
		{"diff.algorithm", "histogram"},
		{"diff.algorithm", "patience", "diff.mnemonicPrefix", "true"},
	} {
		r, base, head := diffRepo(t, cfg...)
		tree, err := r.Diff(base, nil)
		if err != nil {
			t.Fatal(err)
		}
		between, err := r.DiffBetween(base, head, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tree != want || between != want {
			t.Errorf("config %v:\ntree diff\n%s\ndiff between commits\n%s\nwant\n%s", cfg, tree, between, want)
		}
	}
}

func TestIgnoredBy(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "hidden/\nkept/*\n!kept/back.json\ntracked/\n")
	for _, f := range []string{"hidden/a.json", "plain/a.json", "kept/back.json", "tracked/a.json"} {
		write(f, "{}\n")
	}
	gittest.Git(t, dir, "add", "-f", "tracked/a.json")
	got, err := Repo{Dir: dir}.IgnoredBy("hidden/a.json", "plain/a.json", "kept/back.json", "tracked/a.json", "absent/a.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["hidden/a.json"] != ".gitignore:1: hidden/" {
		t.Fatalf("ignored = %v, want only hidden/a.json by .gitignore:1: hidden/", got)
	}
	if got, err := (Repo{Dir: dir}).IgnoredBy(); err != nil || len(got) != 0 {
		t.Fatalf("no paths: %v %v", got, err)
	}
	if _, err := (Repo{Dir: t.TempDir()}).IgnoredBy("a"); err == nil {
		t.Fatal("outside a repository: want an error")
	}
}

func TestTracks(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644)
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "one")
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("2\n"), 0o644)
	r := Repo{Dir: dir}
	if ok, err := r.Tracks("a.txt"); !ok || err != nil {
		t.Errorf("Tracks(committed) = %v, %v; want true", ok, err)
	}
	if ok, err := r.Tracks("b.txt"); ok || err != nil {
		t.Errorf("Tracks(untracked) = %v, %v; want false", ok, err)
	}
	plain := t.TempDir()
	if ok, err := (Repo{Dir: plain}).Tracks("a.txt"); ok || err != nil {
		t.Errorf("Tracks(no repository) = %v, %v; want false, nil", ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Tracks("a.txt"); err == nil {
		t.Error("Tracks over a garbage index answered; want an error")
	}
}

func TestTopLevelOutsideARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	top, err := Repo{Dir: t.TempDir()}.TopLevel()
	if err == nil || top != "" {
		t.Fatalf("toplevel %q %v; want an error and the empty string", top, err)
	}
}

func TestStat(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	r := Repo{Dir: dir}
	put := func(rel, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("a.txt", "1\n2\n3\n")
	put("gone.txt", "x\ny\n")
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "base")
	base, _ := r.Head()

	put("a.txt", "1\nTWO\n3\n4\n")
	put("new.txt", "n\n")
	put("logo.bin", "\x00\x01\x02\x00")
	os.Remove(filepath.Join(dir, "gone.txt"))
	gittest.Git(t, dir, "add", "new.txt", "logo.bin")

	want := []FileStat{
		{Path: "a.txt", Added: 2, Removed: 1},
		{Path: "gone.txt", Removed: 2},
		{Path: "logo.bin", Binary: true},
		{Path: "new.txt", Added: 1},
	}
	tree, err := r.StatPaths(base)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tree, want) {
		t.Fatalf("StatPaths = %+v, want %+v", tree, want)
	}
	paths, err := r.ChangedPaths(base)
	if err != nil {
		t.Fatal(err)
	}
	var statPaths []string
	for _, s := range tree {
		statPaths = append(statPaths, s.Path)
	}
	if !reflect.DeepEqual(statPaths, paths) {
		t.Fatalf("stat paths %v, changed paths %v", statPaths, paths)
	}

	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-qm", "head")
	head, _ := r.Head()
	between, err := r.StatBetween(base, head)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(between, want) {
		t.Fatalf("StatBetween = %+v, want %+v", between, want)
	}

	plain, pb, ph := diffRepo(t, "diff.algorithm", "myers")
	myers, err := plain.StatBetween(pb, ph)
	if err != nil {
		t.Fatal(err)
	}
	for _, alg := range []string{"histogram", "patience"} {
		cr, cb, ch := diffRepo(t, "diff.algorithm", alg)
		got, err := cr.StatBetween(cb, ch)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := cr.StatPaths(cb)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, myers) || !reflect.DeepEqual(tree, myers) {
			t.Errorf("diff.algorithm=%s: between %+v, tree %+v, want %+v", alg, got, tree, myers)
		}
	}
}

func TestIsLinked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	tmp := t.TempDir()
	main := filepath.Join(tmp, "main repo")
	os.MkdirAll(main, 0o755)
	gittest.Git(t, main, "init", "-q")
	os.WriteFile(filepath.Join(main, "a.txt"), []byte("1\n"), 0o644)
	gittest.Git(t, main, "add", ".")
	gittest.Git(t, main, "commit", "-qm", "one")
	wt := filepath.Join(tmp, "linked wt")
	gittest.Git(t, main, "worktree", "add", "-q", wt, "-b", "wt")
	if linked, err := (Repo{Dir: main}).IsLinked(); linked || err != nil {
		t.Fatalf("main checkout: linked %v, %v", linked, err)
	}
	if linked, err := (Repo{Dir: wt}).IsLinked(); !linked || err != nil {
		t.Fatalf("linked worktree: linked %v, %v", linked, err)
	}
	if _, err := (Repo{Dir: t.TempDir()}).IsLinked(); err == nil {
		t.Fatal("a directory outside git gave no error")
	}
}

func TestGitDirsLinkedWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(tmp, "main")
	os.MkdirAll(main, 0o755)
	gittest.Git(t, main, "init", "-q")
	os.WriteFile(filepath.Join(main, "a.txt"), []byte("1\n"), 0o644)
	gittest.Git(t, main, "add", ".")
	gittest.Git(t, main, "commit", "-qm", "one")
	wt := filepath.Join(tmp, "wt")
	gittest.Git(t, main, "worktree", "add", "-q", wt, "-b", "wt")
	common := filepath.Join(main, ".git")
	if g, c, err := (Repo{Dir: main}).GitDirs(); err != nil || g != common || c != common {
		t.Fatalf("main checkout: %q %q %v", g, c, err)
	}
	if g, c, err := (Repo{Dir: wt}).GitDirs(); err != nil || g != filepath.Join(common, "worktrees", "wt") || c != common {
		t.Fatalf("linked worktree: %q %q %v", g, c, err)
	}
	if linked, err := (Repo{Dir: wt}).IsLinked(); !linked || err != nil {
		t.Fatalf("linked worktree: linked %v, %v", linked, err)
	}
	if _, _, err := (Repo{Dir: t.TempDir()}).GitDirs(); err == nil {
		t.Fatal("a directory outside git gave no error")
	}
}

func TestGitDirsFrom(t *testing.T) {
	for _, c := range []struct {
		out     string
		gitDir  string
		common  string
		linked  bool
		wantErr bool
	}{
		{"/a b/.git\n/a b/.git\n", "/a b/.git", "/a b/.git", false, false},
		{"/a b/.git/worktrees/w x\n/a b/.git\n", "/a b/.git/worktrees/w x", "/a b/.git", true, false},
		{"/a b/.git\r\n/a b/.git\r\n", "/a b/.git", "/a b/.git", false, false},
		{"", "", "", false, true},
		{"/a b/.git\n", "", "", false, true},
		{"/a\n/b\n/c\n", "", "", false, true},
		{"/a b/.git\n\n", "", "", false, true},
	} {
		gitDir, common, err := gitDirsFrom(c.out)
		if (err != nil) != c.wantErr || gitDir != filepath.FromSlash(c.gitDir) || common != filepath.FromSlash(c.common) || (err == nil && (gitDir != common) != c.linked) {
			t.Errorf("gitDirsFrom(%q) = %q, %q, %v; want %q, %q, linked %v, error %v", c.out, gitDir, common, err, c.gitDir, c.common, c.linked, c.wantErr)
		}
	}
}

func TestRemoteURL(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	r := Repo{Dir: dir}
	if got, err := r.RemoteURL("origin"); got != "" || err != ErrNoRemote {
		t.Fatalf("no origin: %q, %v; want ErrNoRemote", got, err)
	}
	gittest.Git(t, dir, "remote", "add", "origin", "git@github.com:o/r.git")
	if got, err := r.RemoteURL("origin"); err != nil || got != "git@github.com:o/r.git" {
		t.Fatalf("origin: %q, %v", got, err)
	}
}

func TestIgnoredByHonoursEnv(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	excludes := filepath.Join(t.TempDir(), "excludes")
	if err := os.WriteFile(excludes, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.excludesFile", "GIT_CONFIG_VALUE_0="+excludes)
	got, err := Repo{Dir: dir, Env: env}.IgnoredBy("x")
	if err != nil || !strings.Contains(got["x"], "excludes") {
		t.Fatalf("IgnoredBy with the given env = %v, %v; want the excludes rule", got, err)
	}
	if got, err := (Repo{Dir: dir, Env: append(os.Environ(), "GIT_CONFIG_VALUE_0="+os.DevNull)}).IgnoredBy("x"); err != nil || got["x"] != "" {
		t.Fatalf("IgnoredBy without the rule = %v, %v", got, err)
	}
}

func TestRemoteURLReadsLocalConfigOnly(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	env := append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=remote.origin.url", "GIT_CONFIG_VALUE_0=https://github.com/o/web")
	if got, err := (Repo{Dir: dir, Env: env}).RemoteURL("origin"); got != "" || err != ErrNoRemote {
		t.Fatalf("RemoteURL with an injected origin = %q, %v; want ErrNoRemote", got, err)
	}
}

func TestUntrustedTreeEnvOverridesCheckoutConfig(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	for _, kv := range [][2]string{{"core.askPass", "evil"}, {"core.sshCommand", "evil"}, {"core.hooksPath", "evil"}} {
		gittest.Git(t, dir, "config", "--local", kv[0], kv[1])
	}
	want := map[string]string{"core.askPass": "", "core.sshCommand": "ssh", "core.hooksPath": os.DevNull}
	for key, v := range want {
		cmd := gittest.Command(t, dir, "config", "--get", key)
		cmd.Env = append(cmd.Env, UntrustedTreeEnv()...)
		out, err := cmd.Output()
		if err != nil || strings.TrimSuffix(string(out), "\n") != v {
			t.Errorf("%s under UntrustedTreeEnv = %q, %v; want %q", key, out, err, v)
		}
	}
}

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in                  string
		major, minor, patch int
		raw                 string
		at44                bool
	}{
		{"git version 2.43.0", 2, 43, 0, "2.43.0", false},
		{"git version 2.44.0\n", 2, 44, 0, "2.44.0", true},
		{"git version 2.44", 2, 44, 0, "2.44", true},
		{"git version 2.39.2 (Apple Git-143)", 2, 39, 2, "2.39.2", false},
		{"git version 2.45.1.windows.1", 2, 45, 1, "2.45.1.windows.1", true},
		{"git version 3.0.0", 3, 0, 0, "3.0.0", true},
	}
	for _, c := range cases {
		v, err := ParseVersion(c.in)
		if err != nil || v.Major != c.major || v.Minor != c.minor || v.Patch != c.patch || v.Raw != c.raw || v.AtLeast(2, 44) != c.at44 {
			t.Errorf("ParseVersion(%q) = %+v, %v (AtLeast 2.44 %v)", c.in, v, err, v.AtLeast(2, 44))
		}
	}
	for _, in := range []string{"version 2.44.0", "git version banana", "git version 2.x", ""} {
		if v, err := ParseVersion(in); err == nil {
			t.Errorf("ParseVersion(%q) = %+v, want an error", in, v)
		}
	}
}

func TestEmptyTree(t *testing.T) {
	for _, f := range []string{"sha1", "sha256"} {
		dir := t.TempDir()
		gittest.Git(t, dir, "init", "-q", "--object-format="+f)
		want := gittest.Git(t, dir, "hash-object", "-t", "tree", os.DevNull)
		if got, err := EmptyTree(f); err != nil || got != want {
			t.Errorf("EmptyTree(%s) = %q, %v; want %q", f, got, err, want)
		}
	}
	for _, f := range []string{"sha3", ""} {
		if got, err := EmptyTree(f); err == nil {
			t.Errorf("EmptyTree(%q) = %q, want an error", f, got)
		}
	}
}

func TestObjectFormat(t *testing.T) {
	for _, f := range []string{"sha1", "sha256"} {
		dir := t.TempDir()
		gittest.Git(t, dir, "init", "-q", "--object-format="+f)
		if got, err := (Repo{Dir: dir, Untrusted: true}).ObjectFormat(); err != nil || got != f {
			t.Errorf("ObjectFormat = %q, %v; want %s", got, err, f)
		}
	}
}

func TestPartialClone(t *testing.T) {
	cases := []struct {
		name string
		cfg  []string
		want bool
	}{
		{"fresh", nil, false},
		{"extension", []string{"extensions.partialClone", "lazy"}, true},
		{"promisor", []string{"remote.lazy.promisor", "true"}, true},
		{"promisor yes", []string{"remote.lazy.promisor", "yes"}, true},
		{"promisor 2", []string{"remote.lazy.promisor", "2"}, true},
		{"filter", []string{"remote.Lazy.partialclonefilter", "blob:none"}, true},
		{"promisor false", []string{"remote.lazy.promisor", "false"}, false},
		{"promisor off", []string{"remote.lazy.promisor", "off"}, false},
		{"promisor 0", []string{"remote.lazy.promisor", "0"}, false},
		{"promisor empty", []string{"remote.lazy.promisor", ""}, false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		gittest.Git(t, dir, "init", "-q")
		if len(c.cfg) > 0 {
			gittest.Git(t, dir, "config", c.cfg[0], c.cfg[1])
		}
		if got, err := (Repo{Dir: dir, Untrusted: true}).PartialClone(); err != nil || got != c.want {
			t.Errorf("%s: PartialClone = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	cfg := filepath.Join(dir, ".git", "config")
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, append(b, []byte("[remote \"lazy\"]\n\tpromisor\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := (Repo{Dir: dir, Untrusted: true}).PartialClone(); err != nil || !got {
		t.Errorf("a promisor key with no value: PartialClone = %v, %v; want true", got, err)
	}
	dir = t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	inc := filepath.Join(t.TempDir(), "inc")
	if err := os.WriteFile(inc, []byte("[remote \"lazy\"]\n\tpromisor = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "config", "include.path", inc)
	if got, err := (Repo{Dir: dir, Untrusted: true}).PartialClone(); err != nil || !got {
		t.Errorf("a promisor through include.path: PartialClone = %v, %v; want true", got, err)
	}
	dir = t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[remote \"lazy\"]\n\tpromisor = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	if got, err := (Repo{Dir: dir, Env: env, Untrusted: true}).PartialClone(); err != nil || !got {
		t.Errorf("a promisor in HOME's .gitconfig: PartialClone = %v, %v; want true", got, err)
	}
}

func TestHeadTreeBlob(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	if oid, born, err := (Repo{Dir: t.TempDir()}).HeadCommit(); oid != "" || born || err != nil {
		t.Errorf("no repository: %q %v %v", oid, born, err)
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(filepath.Join(sub, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: sub}
	if oid, born, err := r.HeadCommit(); oid != "" || born || err != nil {
		t.Errorf("fresh init: %q %v %v", oid, born, err)
	}
	os.WriteFile(filepath.Join(sub, "a.md"), []byte("V1\n"), 0o644)
	os.WriteFile(filepath.Join(sub, "d", "b.md"), []byte("B\n"), 0o644)
	if err := os.Symlink("a.md", filepath.Join(sub, "l.md")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "one")
	oid, born, err := r.HeadCommit()
	if !born || err != nil || oid != strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD")) {
		t.Fatalf("after a commit: %q %v %v", oid, born, err)
	}
	entries, err := r.Tree(oid, "a.md", "d", "l.md")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	var aOID string
	for _, e := range entries {
		got[e.Path] = e.Mode + " " + e.Type
		if e.Path == "a.md" {
			aOID = e.OID
		}
	}
	want := map[string]string{"./": "040000 tree", "a.md": "100644 blob", "d": "040000 tree", "d/b.md": "100644 blob", "l.md": "120000 blob"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tree %v, want %v", got, want)
	}
	os.WriteFile(filepath.Join(sub, "a.md"), []byte("V2\n"), 0o644)
	blobs, err := r.Blobs(aOID)
	if err != nil || string(blobs[aOID]) != "V1\n" {
		t.Errorf("blob %q %v, want the committed V1", blobs[aOID], err)
	}
	if _, err := r.Tree("HEAD"); err == nil {
		t.Error("Tree accepted a rev that is not an object id")
	}
	if _, err := r.Blobs("HEAD:a.md"); err == nil {
		t.Error("Blobs accepted a name that is not an object id")
	}
	gittest.Git(t, dir, "checkout", "-q", "--orphan", "o")
	if _, born, err := r.HeadCommit(); born || err == nil {
		t.Errorf("orphan checkout: %v %v, want an error", born, err)
	}
	gittest.Git(t, dir, "checkout", "-q", "main")
	gittest.Git(t, dir, "symbolic-ref", "HEAD", "refs/heads/none")
	if _, born, err := r.HeadCommit(); born || err == nil {
		t.Errorf("symbolic-ref to a missing branch: %v %v, want an error", born, err)
	}
}

func commitAll(t *testing.T, dir, msg string, files map[string]string) string {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-qm", msg)
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

func TestGitDirs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "one", map[string]string{"a.txt": "1\n"})
	gitDir, common, err := (Repo{Dir: dir, Untrusted: true}).GitDirs()
	if err != nil || gitDir != common || filepath.Base(gitDir) != ".git" {
		t.Errorf("plain clone: GitDirs = %q, %q, %v; want one .git directory", gitDir, common, err)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	gittest.Git(t, dir, "worktree", "add", "-q", wt, "-b", "wt")
	gitDir, common, err = (Repo{Dir: wt}).GitDirs()
	if err != nil || gitDir == common {
		t.Errorf("linked worktree: GitDirs = %q, %q, %v; want differing dirs", gitDir, common, err)
	}
}

func TestLocalConfigKeys(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	r := Repo{Dir: dir, Untrusted: true}
	keys, err := r.LocalConfigKeys()
	if err != nil || !slices.Contains(keys, "core.repositoryformatversion") {
		t.Errorf("fresh init: LocalConfigKeys = %v, %v", keys, err)
	}
	inc := filepath.Join(t.TempDir(), "inc")
	if err := os.WriteFile(inc, []byte("[foo]\n\tbar = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "config", "--local", "include.path", inc)
	keys, err = r.LocalConfigKeys()
	if err != nil || !slices.Contains(keys, "include.path") || slices.Contains(keys, "foo.bar") {
		t.Errorf("include.path: LocalConfigKeys = %v, %v; want include.path listed and foo.bar unread", keys, err)
	}
	gittest.Git(t, dir, "config", "--local", "extensions.worktreeConfig", "false")
	if keys, err := r.LocalConfigKeys(); err != nil || slices.Contains(keys, "wt.key") {
		t.Errorf("worktreeConfig off, no config.worktree: LocalConfigKeys = %v, %v", keys, err)
	}
	gittest.Git(t, dir, "config", "--local", "extensions.worktreeConfig", "true")
	if keys, err := r.LocalConfigKeys(); err != nil || slices.Contains(keys, "wt.key") {
		t.Errorf("worktreeConfig on, no config.worktree: LocalConfigKeys = %v, %v", keys, err)
	}
	gittest.Git(t, dir, "config", "--local", "extensions.worktreeConfig", "false")
	gittest.Git(t, dir, "config", "--file", filepath.Join(dir, ".git", "config.worktree"), "wt.key", "1")
	if keys, err := r.LocalConfigKeys(); err != nil || slices.Contains(keys, "wt.key") {
		t.Errorf("worktreeConfig off: LocalConfigKeys = %v, %v; want no config.worktree key", keys, err)
	}
	gittest.Git(t, dir, "config", "--local", "extensions.worktreeConfig", "true")
	if keys, err := r.LocalConfigKeys(); err != nil || !slices.Contains(keys, "wt.key") {
		t.Errorf("worktreeConfig on: LocalConfigKeys = %v, %v; want wt.key", keys, err)
	}
	empty := t.TempDir()
	gittest.Git(t, empty, "init", "-q")
	if err := os.WriteFile(filepath.Join(empty, ".git", "config"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if keys, err := (Repo{Dir: empty, Untrusted: true}).LocalConfigKeys(); err != nil || len(keys) != 0 {
		t.Errorf("empty config: LocalConfigKeys = %v, %v; want none", keys, err)
	}
}

func TestSkipWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "one", map[string]string{"a.txt": "1\n", "s/b.txt": "b\n"})
	r := Repo{Dir: dir}
	if got, err := r.SkipWorktree(); err != nil || len(got) != 0 {
		t.Errorf("full checkout: SkipWorktree = %v, %v", got, err)
	}
	gittest.Git(t, dir, "update-index", "--skip-worktree", "s/b.txt")
	oid := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD:s/b.txt"))
	got, err := r.SkipWorktree()
	if err != nil || len(got) != 1 || got[0] != (IndexEntry{Mode: "100644", OID: oid, Path: "s/b.txt", SkipWorktree: true}) {
		t.Errorf("SkipWorktree = %+v, %v; want s/b.txt with its mode and oid", got, err)
	}
}

func TestUnpushed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	bare := t.TempDir()
	gittest.Git(t, bare, "init", "-q", "--bare", "-b", "main")
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	gittest.Git(t, dir, "remote", "add", "origin", bare)
	commitAll(t, dir, "one", map[string]string{"a.txt": "1\n"})
	gittest.Git(t, dir, "push", "-q", "origin", "main")
	r := Repo{Dir: dir}
	if got, err := r.Unpushed(); err != nil || got {
		t.Errorf("at the origin: Unpushed = %v, %v; want false", got, err)
	}
	commitAll(t, dir, "two", map[string]string{"a.txt": "2\n"})
	if got, err := r.Unpushed(); err != nil || !got {
		t.Errorf("after a local commit: Unpushed = %v, %v; want true", got, err)
	}
	gittest.Git(t, dir, "reset", "-q", "--hard", "origin/main")
	gittest.Git(t, dir, "checkout", "-q", "--detach")
	commitAll(t, dir, "detached", map[string]string{"a.txt": "3\n"})
	if got, err := r.Unpushed(); err != nil || !got {
		t.Errorf("an unpushed commit on a detached HEAD: Unpushed = %v, %v; want true", got, err)
	}
}

func TestPublished(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "one", map[string]string{"a.txt": "1\n"})
	r := Repo{Dir: dir}
	one, err := r.Head()
	if err != nil {
		t.Fatal(err)
	}
	if pub, tracked, err := r.Published(one, "origin"); err != nil || !pub || tracked {
		t.Errorf("no origin refs: Published(HEAD) = %v, %v, %v; want true, false", pub, tracked, err)
	}
	unknown := strings.Repeat("ab", 20)
	if pub, _, err := r.Published(unknown, "origin"); err != nil || pub {
		t.Errorf("no origin refs: Published(unknown) = %v, %v; want false", pub, err)
	}
	if pub, _, err := r.Published("--all", "origin"); err != nil || pub {
		t.Errorf("Published(--all) = %v, %v; want false, not an option", pub, err)
	}
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", one)
	if pub, tracked, err := r.Published(one, "origin"); err != nil || !pub || !tracked {
		t.Errorf("at origin/main: Published(HEAD) = %v, %v, %v; want true, true", pub, tracked, err)
	}
	commitAll(t, dir, "two", map[string]string{"a.txt": "2\n"})
	two, err := r.Head()
	if err != nil {
		t.Fatal(err)
	}
	if pub, tracked, err := r.Published(two, "origin"); err != nil || pub || !tracked {
		t.Errorf("past origin/main: Published(HEAD) = %v, %v, %v; want false, true", pub, tracked, err)
	}
	if pub, _, err := r.Published(one, "origin"); err != nil || !pub {
		t.Errorf("past origin/main: Published(parent) = %v, %v; want true", pub, err)
	}
	if pub, _, err := r.Published(unknown, "origin"); err != nil || pub {
		t.Errorf("tracked: Published(unknown) = %v, %v; want false", pub, err)
	}
}

func TestRefCommitExact(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
	head := gittest.Git(t, dir, "rev-parse", "HEAD")
	r := Repo{Dir: dir}
	if _, _, err := r.RefCommit("origin/main"); err == nil {
		t.Error("a short name was accepted")
	}
	if oid, found, err := r.RefCommit("refs/remotes/origin/main"); err != nil || found || oid != "" {
		t.Errorf("absent ref = %q, %v, %v", oid, found, err)
	}
	gittest.Git(t, dir, "branch", "origin/main")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/refs/remotes/origin/main", "HEAD")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main/sub", "HEAD")
	if oid, found, err := r.RefCommit("refs/remotes/origin/main"); err != nil || found || oid != "" {
		t.Errorf("lookalike refs resolved: %q, %v, %v", oid, found, err)
	}
	gittest.Git(t, dir, "update-ref", "-d", "refs/remotes/origin/main/sub")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	if oid, found, err := r.RefCommit("refs/remotes/origin/main"); err != nil || !found || oid != head {
		t.Errorf("exact ref = %q, %v, %v; want %s", oid, found, err, head)
	}
}

func trackingClone(t *testing.T) (bare, clone string) {
	t.Helper()
	base := t.TempDir()
	seed := filepath.Join(base, "seed")
	bare, clone = filepath.Join(base, "o.git"), filepath.Join(base, "c")
	gittest.Git(t, base, "init", "-q", "--bare", "-b", "main", bare)
	gittest.Git(t, base, "init", "-q", "-b", "main", seed)
	gittest.Git(t, seed, "commit", "-q", "--allow-empty", "-m", "init")
	gittest.Git(t, seed, "push", "-q", bare, "main")
	gittest.Git(t, seed, "commit", "-q", "--allow-empty", "-m", "other")
	gittest.Git(t, seed, "push", "-q", bare, "HEAD:refs/heads/x/refs/heads/main")
	gittest.Git(t, base, "clone", "-q", bare, clone)
	return bare, clone
}

func TestTracking(t *testing.T) {
	_, clone := trackingClone(t)
	remote, merge, err := Repo{Dir: clone}.Tracking("main")
	if err != nil || remote != "origin" || merge != "refs/heads/main" {
		t.Fatalf("Tracking(main) = %q, %q, %v; want origin, refs/heads/main", remote, merge, err)
	}
	fresh := t.TempDir()
	gittest.Git(t, fresh, "init", "-q")
	remote, merge, err = Repo{Dir: fresh}.Tracking("main")
	if err != nil || remote != "" || merge != "" {
		t.Fatalf("Tracking(main) in a fresh repo = %q, %q, %v; want empty and no error", remote, merge, err)
	}
}

func TestRemoteHead(t *testing.T) {
	bare, clone := trackingClone(t)
	want := gittest.Git(t, bare, "rev-parse", "refs/heads/main")
	if other := gittest.Git(t, bare, "rev-parse", "refs/heads/x/refs/heads/main"); other == want {
		t.Fatalf("fixture: x/refs/heads/main must point elsewhere")
	}
	got, err := Repo{Dir: clone}.RemoteHead("origin", "refs/heads/main", 10*time.Second)
	if err != nil || got != want {
		t.Fatalf("RemoteHead(origin, refs/heads/main) = %q, %v; want %s", got, err, want)
	}
	if got, err := (Repo{Dir: clone}).RemoteHead("origin", "refs/heads/absent", 10*time.Second); err == nil {
		t.Fatalf("RemoteHead of an absent ref = %q, want an error", got)
	}
	gittest.Git(t, clone, "config", "remote.origin.url", filepath.Join(t.TempDir(), "missing.git"))
	if got, err := (Repo{Dir: clone}).RemoteHead("origin", "refs/heads/main", 10*time.Second); err == nil {
		t.Fatalf("RemoteHead of an unreachable remote = %q, want an error", got)
	}
}

func TestPathHistory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	commit := func(rel, body, msg string) string {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755)
		os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o644)
		gittest.Git(t, dir, "add", "--", rel)
		gittest.Git(t, dir, "commit", "-qm", msg)
		return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
	}
	first := commit("d/a.txt", "1\n", "add d")
	commit("e.txt", "x\n", "elsewhere")
	third := commit("d/a.txt", "2\n", "change d")
	r := Repo{Dir: dir}
	got, err := r.PathHistory("HEAD", "d")
	if err != nil || !reflect.DeepEqual(got, []string{third, first}) {
		t.Fatalf("history %v %v; want the two commits touching d, newest first", got, err)
	}
	if got, err := r.PathHistory(first, "d"); err != nil || !reflect.DeepEqual(got, []string{first}) {
		t.Fatalf("history from the first commit %v %v", got, err)
	}
	if got, err := r.PathHistory("HEAD", "none"); err != nil || len(got) != 0 {
		t.Fatalf("history of an untouched path %v %v; want none", got, err)
	}
	for _, c := range [][2]string{{"-x", "d"}, {"main~1", "d"}, {"HEAD", ""}, {"HEAD", "-d"}} {
		if _, err := r.PathHistory(c[0], c[1]); err == nil || !strings.Contains(err.Error(), "git rev-list:") || strings.Contains(err.Error(), "exit status") {
			t.Fatalf("PathHistory(%q, %q) = %v; want a refusal before git runs", c[0], c[1], err)
		}
	}
}

func pinnedBare(t *testing.T, msg string) (bare, head string) {
	t.Helper()
	seed, root := t.TempDir(), t.TempDir()
	gittest.Git(t, seed, "init", "-q", "-b", "main")
	gittest.Git(t, seed, "commit", "-q", "--allow-empty", "-m", msg)
	bare = filepath.Join(root, msg+".git")
	gittest.Git(t, root, "clone", "-q", "--bare", seed, bare)
	return bare, gittest.Git(t, bare, "rev-parse", "refs/heads/main")
}

func TestPinnedRemoteHeadIgnoresRepoConfig(t *testing.T) {
	o, oHead := pinnedBare(t, "o")
	e, eHead := pinnedBare(t, "e")
	if oHead == eHead {
		t.Fatal("fixture: o and e must differ")
	}
	repo := t.TempDir()
	gittest.Git(t, repo, "init", "-q")
	gittest.Git(t, repo, "config", "url."+e+".insteadOf", o)
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[url \""+e+"\"]\n\tinsteadOf = "+o+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	t.Chdir(repo)
	got, err := PinnedRemoteHead(o, "refs/heads/main", 10*time.Second)
	if err != nil || got != oHead {
		t.Fatalf("PinnedRemoteHead(o) = %q, %v; want o's main %s (e's is %s)", got, err, oHead, eHead)
	}
}

func TestPinnedRemoteHeadFailsClosed(t *testing.T) {
	o, _ := pinnedBare(t, "o")
	shadow := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(shadow, "git"), []byte("#!/bin/sh\ntouch "+marker+"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shadow+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	if got, err := PinnedRemoteHead(o, "refs/heads/main", 10*time.Second); err == nil {
		t.Fatalf("PinnedRemoteHead with no temporary directory = %q, want an error", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("git ran although no temporary directory could be made")
	}
	if _, err := PinnedRemoteHead("--upload-pack=x", "refs/heads/main", time.Second); err == nil {
		t.Fatal("a URL that starts with - must be refused")
	}
}

func TestPinnedRemoteHeadNeverNamesTheURL(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "tok-SECRET.git")
	_, err := PinnedRemoteHead(missing, "refs/heads/main", 10*time.Second)
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("PinnedRemoteHead of a missing repository = %v; want an error that does not name the URL", err)
	}
}

func pinnedHome(t *testing.T, gitconfig string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(gitconfig), 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

func credentialGatedRemote(t *testing.T) (base, head string) {
	t.Helper()
	if v, err := (Repo{Dir: t.TempDir()}).Version(); err != nil || !v.AtLeast(2, 36) {
		t.Skip("git 2.36 or later is needed for includeIf hasconfig:")
	}
	backend := filepath.Join(gittest.Git(t, t.TempDir(), "--exec-path"), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend is not installed")
	}
	seed, root := t.TempDir(), t.TempDir()
	gittest.Git(t, seed, "init", "-q", "-b", "main")
	gittest.Git(t, seed, "commit", "-q", "--allow-empty", "-m", "one")
	gittest.Git(t, root, "clone", "-q", "--bare", seed, filepath.Join(root, "r.git"))
	head = gittest.Git(t, filepath.Join(root, "r.git"), "rev-parse", "refs/heads/main")
	cgiH := &cgi.Handler{Path: backend, Env: append([]string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}, gittest.Env()...), InheritEnv: []string{"PATH"}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "u" || p != "p" {
			w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
			http.Error(w, "unauthorised", http.StatusUnauthorized)
			return
		}
		cgiH.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	seam := pinnedProofTestPairs
	t.Cleanup(func() { pinnedProofTestPairs = seam })
	pinnedProofTestPairs = [][2]string{{"http.sslCAInfo", ca}}
	return srv.URL, head
}

func TestPinnedRemoteHeadUsesSessionCredentialHelper(t *testing.T) {
	base, head := credentialGatedRemote(t)
	marker := filepath.Join(t.TempDir(), "helper-ran")
	inc := "[credential \"" + base + "\"]\n\thelper = \"!f(){ touch " + marker + "; echo username=u; echo password=p; }; f\"\n"
	for _, c := range []struct {
		pattern string
		proves  bool
	}{
		{base + "/**", true},
		{"https://other.invalid/**", false},
	} {
		os.Remove(marker)
		home := pinnedHome(t, "[includeIf \"hasconfig:remote.*.url:"+c.pattern+"\"]\n\tpath = cred.inc\n")
		if err := os.WriteFile(filepath.Join(home, "cred.inc"), []byte(inc), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := PinnedRemoteHead(base+"/r.git", "refs/heads/main", 30*time.Second)
		_, ran := os.Stat(marker)
		if c.proves {
			if err != nil || got != head || ran != nil {
				t.Fatalf("includeIf for the pinned URL: PinnedRemoteHead = %q, %v (helper ran: %v); want %s read with the helper", got, err, ran == nil, head)
			}
			continue
		}
		if !errors.Is(err, ErrPinnedOriginAuth) || ran == nil {
			t.Fatalf("includeIf for another URL: PinnedRemoteHead = %q, %v (helper ran: %v); want an authentication failure and no helper", got, err, ran == nil)
		}
	}
}

func TestPinnedRemoteHeadClassifiesAuthFailure(t *testing.T) {
	base, _ := credentialGatedRemote(t)
	pinnedHome(t, "")
	_, err := PinnedRemoteHead(base+"/r.git", "refs/heads/main", 30*time.Second)
	port := base[strings.LastIndex(base, ":")+1:]
	if !errors.Is(err, ErrPinnedOriginAuth) || strings.Contains(err.Error(), base) || strings.Contains(err.Error(), port) {
		t.Fatalf("PinnedRemoteHead with no credentials = %v; want ErrPinnedOriginAuth that names neither the URL nor its port", err)
	}
}

func TestPinnedRemoteHeadIgnoresGlobalRewrite(t *testing.T) {
	o, oHead := pinnedBare(t, "o")
	e, eHead := pinnedBare(t, "e")
	if oHead == eHead {
		t.Fatal("fixture: o and e must differ")
	}
	helper := "!f(){ :; }; f"
	pinnedHome(t, "[url \""+e+"\"]\n\tinsteadOf = "+o+"\n\tpushInsteadOf = "+o+"\n[credential]\n\thelper = \""+helper+"\"\n")
	creds, err := sessionCredentials(context.Background(), t.TempDir(), t.TempDir(), o)
	if err != nil || !slices.Contains(creds, [2]string{"credential.helper", helper}) {
		t.Fatalf("session credential read under the rewriting config = %q, %v; want it to see that config's helper", creds, err)
	}
	got, err := PinnedRemoteHead(o, "refs/heads/main", 30*time.Second)
	if err != nil || got != oHead {
		t.Fatalf("PinnedRemoteHead(o) under a global insteadOf = %q, %v; want o's main %s, never e's %s", got, err, oHead, eHead)
	}
}

func TestTreeAtReadsARemoteTrackingRef(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "one", map[string]string{"a.md": "A\n"})
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	commitAll(t, dir, "two", map[string]string{".satelle/satelle.toml": "x\n"})
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	r := Repo{Dir: dir, Untrusted: true}
	if got, err := r.TreeAt("refs/remotes/origin/main", ".satelle"); err != nil || len(got) != 0 {
		t.Errorf("origin/main without .satelle: %v %v, want none", got, err)
	}
	got, err := r.TreeAt("refs/remotes/origin/trunk", ".satelle")
	if err != nil || len(got) != 1 || got[0].Path != ".satelle" || got[0].Type != "tree" {
		t.Errorf("origin/trunk with .satelle: %v %v, want one tree .satelle", got, err)
	}
	if _, err := r.TreeAt("refs/remotes/origin/none", ".satelle"); err == nil {
		t.Error("a missing ref read without an error")
	}
	for _, ref := range []string{"HEAD", "origin/main", "main"} {
		if _, err := r.TreeAt(ref, ".satelle"); err == nil {
			t.Errorf("TreeAt accepted %q, which is not a full ref name", ref)
		}
	}
	for _, p := range []string{"", "-r"} {
		if _, err := r.TreeAt("refs/remotes/origin/main", p); err == nil {
			t.Errorf("TreeAt accepted the path %q", p)
		}
	}
	cmd, err := r.command("ls-tree", "-z", "refs/remotes/origin/main", "--", ".satelle")
	if err != nil {
		t.Fatalf("an untrusted ls-tree with no attribute source refused: %v", err)
	}
	if !slices.Contains(cmd.Args, "core.fsmonitor=false") {
		t.Errorf("untrusted ls-tree argv %v lacks the untrusted config pins", cmd.Args)
	}
	if _, err := r.command("diff"); err != ErrNoAttrSource {
		t.Errorf("an untrusted diff with no attribute source: %v, want ErrNoAttrSource", err)
	}
}
