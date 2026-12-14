//go:build unix

package reporeg

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestWithoutUserinfo(t *testing.T) {
	for in, want := range map[string]string{
		"url.https://x-access-token:tok@github.com/.insteadof":         "url.https://github.com/.insteadof",
		"fatal: unable to access 'https://u:p@example.test/o/r/': 403": "fatal: unable to access 'https://example.test/o/r/': 403",
		"git@github.com:o/r.git":                                       "git@github.com:o/r.git",
		"core.askpass":                                                 "core.askpass",
	} {
		if got := withoutUserinfo(in); got != want {
			t.Errorf("withoutUserinfo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSparsePatterns(t *testing.T) {
	if got := SparsePatterns([]string{".satelle/", ".claude/"}); !slices.Equal(got, []string{"/*", "!/.satelle/", "!/.claude/"}) {
		t.Errorf("SparsePatterns = %q", got)
	}
	if got := SparsePatterns(nil); !slices.Equal(got, []string{"/*"}) {
		t.Errorf("SparsePatterns(nil) = %q, want the full checkout", got)
	}
}

func TestExcluded(t *testing.T) {
	ex := []string{".satelle/", "docs/notes.md", "build"}
	for rel, want := range map[string]bool{
		".satelle/x": true, ".satelle/a/b": true, ".satelle2/x": false, "a/.satelle/x": false,
		"docs/notes.md": true, "docs/notes.md.bak": false, "docs/other.md": false,
		"build": true, "build/out": true, "builder/x": false, "src/a": false,
	} {
		if got := Excluded(ex, rel); got != want {
			t.Errorf("Excluded(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestNamesAt(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	reg := Registry{
		Tracked: map[string]Entry{"a": {URL: "https://h.test/o/a"}, "b": {URL: "https://h.test/o/b"}, "c": {URL: "https://h.test/o/c"}},
		Local:   map[string]Local{"a": {Path: filepath.Join(real, "r")}, "b": {Path: filepath.Join(link, "r")}, "gone": {Path: filepath.Join(real, "r")}},
	}
	canon := func(p string) string {
		d, err := filepath.EvalSymlinks(filepath.Dir(p))
		if err != nil {
			return p
		}
		return filepath.Join(d, filepath.Base(p))
	}
	if got := reg.NamesAt(canon(filepath.Join(real, "r")), canon); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("NamesAt = %q, want both names mapped there, and no unregistered or unmapped name", got)
	}
	mapped := reg.MappedPaths(canon)
	if len(mapped) != 2 || mapped["a"] != canon(filepath.Join(real, "r")) || mapped["b"] != mapped["a"] {
		t.Errorf("MappedPaths = %q, want a and b at one canonical path", mapped)
	}
	for n, p := range mapped {
		if !slices.Contains(reg.NamesAt(p, canon), n) {
			t.Errorf("NamesAt(%s) misses %s, which MappedPaths puts there", p, n)
		}
	}
}

func TestInertConfigKey(t *testing.T) {
	for _, k := range []string{
		"core.repositoryformatversion", "core.filemode", "core.bare", "core.logallrefupdates", "core.ignorecase",
		"core.precomposeunicode", "core.symlinks", "core.sparsecheckout", "core.sparsecheckoutcone", "index.sparse",
		"extensions.objectformat", "extensions.refstorage", "extensions.worktreeconfig", "user.name", "user.email",
		"remote.origin.url", "remote.origin.fetch", "branch.main.remote", "branch.main.merge", "branch.feature.x.merge",
	} {
		if !inertConfigKey(k, "origin") {
			t.Errorf("inertConfigKey(%q) = false, want true", k)
		}
	}
	for _, k := range []string{
		"remote.other.url", "remote.origin.pushurl", "remote.origin.uploadpack", "branch.remote", "branch..merge",
		"branch.main.pushremote", "core.worktree", "core.hookspath", "core.askpass", "alias.x", "include.path",
		"includeif.gitdir:/x/.path", "filter.x.smudge", "url.https://e.test/.insteadof", "foo.bar", "user.signingkey",
	} {
		if inertConfigKey(k, "origin") {
			t.Errorf("inertConfigKey(%q) = true, want false", k)
		}
	}
}

func TestOwnGitDir(t *testing.T) {
	tree, _ := gitfacts.EmptyTree("sha1")
	repoAt := func(p string) gitfacts.Repo { return gitfacts.Repo{Dir: p, Untrusted: true, AttrSource: tree} }
	other := t.TempDir()
	gittest.Git(t, other, "init", "-q", "-b", "main")
	if err := ownGitDir(repoAt(other), other); err != nil {
		t.Errorf("a plain repository: %v", err)
	}
	cases := map[string]func(t *testing.T, p string){
		"gitfile": func(t *testing.T, p string) {
			if err := os.WriteFile(filepath.Join(p, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"symlinked .git": func(t *testing.T, p string) {
			if err := os.Symlink(filepath.Join(other, ".git"), filepath.Join(p, ".git")); err != nil {
				t.Fatal(err)
			}
		},
		"commondir redirect": func(t *testing.T, p string) {
			gittest.Git(t, p, "init", "-q", "-b", "main")
			if err := os.WriteFile(filepath.Join(p, ".git", "commondir"), []byte(filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"absent .git": func(*testing.T, string) {},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			p := t.TempDir()
			setup(t, p)
			err := ownGitDir(repoAt(p), p)
			if err == nil || !strings.Contains(err.Error(), "own .git directory") {
				t.Errorf("ownGitDir = %v, want the own-.git-directory refusal", err)
			}
		})
	}
}

func TestProvisionJudgesBeforeAnyGitChild(t *testing.T) {
	f := provisionFix(t, true)
	marker := filepath.Join(t.TempDir(), "ran")
	wrap := t.TempDir()
	if err := os.WriteFile(filepath.Join(wrap, "git"), []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	req := f.request(func(string) error { return errors.New("refused") })
	t.Setenv("PATH", wrap)
	if _, err := Provision(f.reg, req); err == nil || err.Error() != "refused" {
		t.Fatalf("Provision under a refusing judge: %v", err)
	}
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Error("a git child ran before the pre-write judge refused")
	}
	req.Judge = nil
	if _, err := Provision(f.reg, req); err == nil || !strings.Contains(err.Error(), "judge") {
		t.Errorf("a nil judge: %v, want a refusal", err)
	}
	if _, err := os.Lstat(filepath.Dir(f.path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused provision left %s: %v", filepath.Dir(f.path), err)
	}
}

func TestCloneTarget(t *testing.T) {
	empty := t.TempDir()
	full := t.TempDir()
	file := filepath.Join(full, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(t.TempDir(), "dangling")
	if err := os.Symlink(filepath.Join(t.TempDir(), "none"), dangling); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		co   Checkout
		want bool
	}{
		{Checkout{State: CheckoutMissing, Path: filepath.Join(empty, "absent")}, true},
		{Checkout{State: CheckoutMissing, Path: dangling}, false},
		{Checkout{State: CheckoutMissing, Path: empty}, false},
		{Checkout{State: CheckoutMissing}, false},
		{Checkout{State: CheckoutUnreadable, Path: empty}, false},
		{Checkout{State: CheckoutUnreadable, Path: empty, Remote: true}, false},
		{Checkout{State: CheckoutUnreadable, Path: full}, false},
		{Checkout{State: CheckoutUnreadable, Path: file}, false},
		{Checkout{State: CheckoutOK, Path: full, Remote: true}, false},
		{Checkout{State: CheckoutMismatch, Path: full, Remote: true}, false},
		{Checkout{State: CheckoutUnmapped}, false},
		{Checkout{State: CheckoutInvalid}, false},
		{Checkout{State: CheckoutUnsafe, Path: "/a b"}, false},
	} {
		if got := CloneTarget(c.co); got != c.want {
			t.Errorf("CloneTarget(%+v) = %v, want %v", c.co, got, c.want)
		}
	}
}

type provFix struct {
	reg  Registry
	path string
	env  []string
	bare string
}

func provisionFix(t *testing.T, mapped bool) provFix {
	t.Helper()
	home := t.TempDir()
	src := t.TempDir()
	gittest.Git(t, src, "init", "-q", "-b", "main")
	for rel, body := range map[string]string{"src/a": "a\n", ".satelle/x": "x\n"} {
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, src, "add", "-A")
	gittest.Git(t, src, "commit", "-qm", "one")
	bare := filepath.Join(t.TempDir(), "r.git")
	gittest.Git(t, "", "clone", "-q", "--bare", src, bare)
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[url \""+bare+"\"]\n\tinsteadOf = https://example.test/o/r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := provFix{
		reg:  Registry{Tracked: map[string]Entry{"r": {URL: "https://example.test/o/r"}}, Local: map[string]Local{}},
		path: filepath.Join(t.TempDir(), "absent", "r"),
		env:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home},
		bare: bare,
	}
	if mapped {
		f.reg.Local["r"] = Local{Path: f.path}
	}
	return f
}

func (f provFix) request(judge func(string) error) ProvisionRequest {
	tree, _ := gitfacts.EmptyTree("sha1")
	return ProvisionRequest{
		Name: "r", Path: f.path, Remote: "origin", Checkout: f.reg.CheckoutOf("r", f.env), Exclude: []string{".satelle/"}, Env: f.env,
		Open: func() (gitfacts.Repo, error) {
			return gitfacts.Repo{Dir: f.path, Env: f.env, Untrusted: true, AttrSource: tree}, nil
		},
		Judge: judge,
	}
}

func allowAll(string) error { return nil }

func TestProvisionClonesSparse(t *testing.T) {
	f := provisionFix(t, true)
	var judged []string
	res, err := Provision(f.reg, f.request(func(rel string) error {
		judged = append(judged, rel)
		if _, err := os.Lstat(filepath.Join(f.path, rel)); rel != "" && err == nil {
			t.Errorf("%s was on disk when judged", rel)
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != ActionCloned || res.Base != "main" || len(res.Head) != 40 {
		t.Errorf("result %+v", res)
	}
	if !slices.Equal(judged, []string{"", "", "src/a"}) {
		t.Errorf("judged %q, want the checkout and every kept path", judged)
	}
	if _, err := os.Stat(filepath.Join(f.path, "src", "a")); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(filepath.Join(f.path, ".satelle")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".satelle in the working tree: %v", err)
	}
}

func TestProvisionRefusalsWriteNothing(t *testing.T) {
	cases := map[string]func(t *testing.T, f *provFix){
		"unmapped": func(*testing.T, *provFix) {},
		"invalid entry": func(t *testing.T, f *provFix) {
			f.reg.Local["r"] = Local{Path: f.path}
			f.reg.Tracked["r"] = Entry{URL: "https://tok@example.test/o/r"}
		},
		"mismatched origin": func(t *testing.T, f *provFix) {
			f.reg.Local["r"] = Local{Path: f.path}
			if err := os.MkdirAll(f.path, 0o755); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, f.path, "init", "-q")
			gittest.Git(t, f.path, "remote", "add", "origin", "https://example.test/o/other")
		},
		"empty directory": func(t *testing.T, f *provFix) {
			f.reg.Local["r"] = Local{Path: f.path}
			if err := os.MkdirAll(f.path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"non-empty non-git path": func(t *testing.T, f *provFix) {
			f.reg.Local["r"] = Local{Path: f.path}
			if err := os.MkdirAll(f.path, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.path, "keep"), []byte("k"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := provisionFix(t, false)
			setup(t, &f)
			before := listTree(t, filepath.Dir(f.path))
			judged := false
			if _, err := Provision(f.reg, f.request(func(string) error { judged = true; return nil })); err == nil {
				t.Fatal("provisioned, want a refusal")
			}
			if judged {
				t.Error("a refused provision asked the gate, so it reached a git write")
			}
			if after := listTree(t, filepath.Dir(f.path)); !slices.Equal(before, after) {
				t.Errorf("tree changed: %q -> %q", before, after)
			}
		})
	}
}

func TestProvisionFailedCloneLeavesNoPath(t *testing.T) {
	f := provisionFix(t, true)
	if err := os.RemoveAll(f.bare); err != nil {
		t.Fatal(err)
	}
	if _, err := Provision(f.reg, f.request(allowAll)); err == nil {
		t.Fatal("cloned a missing origin")
	}
	if _, err := os.Lstat(filepath.Dir(f.path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed clone left %s: %v", filepath.Dir(f.path), err)
	}
	f = provisionFix(t, true)
	if _, err := Provision(f.reg, f.request(func(string) error { return errors.New("refused") })); err == nil || err.Error() != "refused" {
		t.Fatalf("a gate refusal: %v", err)
	}
	if _, err := os.Lstat(filepath.Dir(f.path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused clone left %s: %v", filepath.Dir(f.path), err)
	}
}

func listTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil {
			out = append(out, strings.TrimPrefix(p, root))
		}
		return nil
	})
	return out
}

func TestExcludeEntryOK(t *testing.T) {
	for _, bad := range []string{"/x", "!x", "-x", "#x", "a/../b", "./a", "a//b", "a*", "a b", "", "..", ".", "../x"} {
		if ExcludeEntryOK(bad) {
			t.Errorf("%q: accepted, want refused", bad)
		}
	}
	for _, good := range []string{".satelle/", "docs/notes.md", "a+b@c/"} {
		if !ExcludeEntryOK(good) {
			t.Errorf("%q: refused, want accepted", good)
		}
	}
}

func TestHeldExcluded(t *testing.T) {
	root := t.TempDir()
	co := filepath.Join(root, "co")
	out := filepath.Join(root, "out")
	for _, f := range []string{filepath.Join(co, ".satelle", "x"), filepath.Join(co, "docs", "notes.md"), filepath.Join(out, "f"), filepath.Join(root, "x"), filepath.Join(co, "plain")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(out, filepath.Join(co, "link")); err != nil {
		t.Fatal(err)
	}

	got := HeldExcluded(co, []string{".satelle/", "docs/notes.md", "build", ".claude/", "link/f", "plain/y"})
	if want := []string{".satelle/", "docs/notes.md"}; !slices.Equal(got, want) {
		t.Errorf("valid entries: held %q, want %q", got, want)
	}

	invalid := []string{"../x", "../out/f", filepath.Join(root, "x"), "/etc/hostname", ".", "", "./", "docs/../.satelle/", "-x", "a b"}
	if got := HeldExcluded(co, invalid); got != nil {
		t.Errorf("invalid entries: held %q, want none", got)
	}

	if got := HeldExcluded(co, nil); len(got) != 0 {
		t.Errorf("no list: held %q", got)
	}
}

func TestHeldExcludedEmptyDirectories(t *testing.T) {
	mkdirs := func(t *testing.T, dirs ...string) {
		t.Helper()
		for _, d := range dirs {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	co := t.TempDir()
	mkdirs(t, filepath.Join(co, ".claude", ".cc-writes", "a", "b"), filepath.Join(co, "empty"))
	if got := HeldExcluded(co, []string{".claude/", "empty", "empty/"}); got != nil {
		t.Errorf("only empty directories: held %q, want none", got)
	}

	cases := []struct {
		name  string
		entry string
		skip  bool
		make  func(t *testing.T, co, deep string)
	}{
		{"regular file", ".claude/", false, func(t *testing.T, co, deep string) {
			if err := os.WriteFile(filepath.Join(deep, "f"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink", ".claude/", false, func(t *testing.T, co, deep string) {
			if err := os.Symlink(t.TempDir(), filepath.Join(deep, "l")); err != nil {
				t.Fatal(err)
			}
		}},
		{"fifo", ".claude/", false, func(t *testing.T, co, deep string) {
			if err := syscall.Mkfifo(filepath.Join(deep, "p"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"unreadable directory", ".claude/", os.Geteuid() == 0, func(t *testing.T, co, deep string) {
			c := filepath.Join(deep, "c")
			mkdirs(t, filepath.Join(c, "d"))
			if err := os.Chmod(c, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(c, 0o755) })
		}},
		{"excluded path a symlink to an empty directory", "lnk", false, func(t *testing.T, co, deep string) {
			if err := os.Symlink(t.TempDir(), filepath.Join(co, "lnk")); err != nil {
				t.Fatal(err)
			}
		}},
		{"excluded path a regular file", "file", false, func(t *testing.T, co, deep string) {
			if err := os.WriteFile(filepath.Join(co, "file"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.skip {
				t.Skip("root reads a directory of mode 0")
			}
			co := t.TempDir()
			deep := filepath.Join(co, ".claude", "a", "b")
			mkdirs(t, deep)
			c.make(t, co, deep)
			if got, want := HeldExcluded(co, []string{c.entry}), []string{c.entry}; !slices.Equal(got, want) {
				t.Errorf("held %q, want %q", got, want)
			}
		})
	}
}
