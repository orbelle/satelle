//go:build unix

package reporeg

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/gittest"
)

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
	if !slices.Equal(judged, []string{"", "src/a"}) {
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
