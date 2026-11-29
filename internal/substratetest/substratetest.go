package substratetest

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

const Env = "SATELLE_SUBSTRATE"

const dirName = ".satelle"

func ModuleRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test's working directory")
			return ""
		}
		dir = parent
	}
}

const globMeta = "*?["

func literal(p string) error {
	if i := strings.IndexAny(p, globMeta); i >= 0 {
		return fmt.Errorf("%s=%s holds the glob character %q: use a path without any of %s", Env, p, p[i], globMeta)
	}
	return nil
}

func resolved(p string) (string, error) {
	dir, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	if err := literal(dir); err != nil {
		return "", err
	}
	return dir, nil
}

func resolve(env, module string) (dir, skip string, err error) {
	if env != "" {
		if !filepath.IsAbs(env) {
			return "", "", fmt.Errorf("%s must be an absolute path, got %s", Env, env)
		}
		if err := literal(env); err != nil {
			return "", "", err
		}
		if fi, serr := os.Stat(env); serr != nil || !fi.IsDir() {
			return "", "", fmt.Errorf("%s=%s is not a directory", Env, env)
		}
		dir, err = resolved(env)
		return dir, "", err
	}
	def := filepath.Join(module, dirName)
	if fi, serr := os.Stat(def); serr == nil && fi.IsDir() {
		dir, err = resolved(def)
		return dir, "", err
	}
	return "", fmt.Sprintf("satelle's substrate is not at %s and %s is unset: set %s to the directory holding it", def, Env, Env), nil
}

func Root(t testing.TB) string {
	t.Helper()
	module := ModuleRoot(t)
	if module == "" {
		return ""
	}
	dir, skip, err := resolve(os.Getenv(Env), module)
	if err != nil {
		t.Fatal(err)
		return ""
	}
	if skip != "" {
		t.Skip(skip)
		return ""
	}
	return dir
}

func Path(t testing.TB, rel string) string {
	t.Helper()
	clean := path.Clean(filepath.ToSlash(rel))
	if !filepath.IsLocal(filepath.FromSlash(clean)) {
		t.Fatalf("%s is not a path inside the repository", rel)
		return ""
	}
	if clean == dirName {
		return Root(t)
	}
	if rest, ok := strings.CutPrefix(clean, dirName+"/"); ok {
		root := Root(t)
		if root == "" {
			return ""
		}
		return filepath.Join(root, filepath.FromSlash(rest))
	}
	return filepath.Join(ModuleRoot(t), filepath.FromSlash(clean))
}

func Rel(t testing.TB, p string) string {
	t.Helper()
	root := Root(t)
	if root == "" {
		return ""
	}
	if r, ok := under(root, p); ok {
		return r
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		if r, ok := under(root, real); ok {
			return r
		}
	}
	t.Fatalf("%s is not under the substrate root %s", p, root)
	return ""
}

func Named(t testing.TB, name string) string {
	t.Helper()
	root := Root(t)
	if root == "" {
		return ""
	}
	return Rel(t, filepath.Join(filepath.Dir(root), filepath.FromSlash(name)))
}

func Pattern(t testing.TB, glob string) string {
	t.Helper()
	if glob != dirName && !strings.HasPrefix(glob, dirName+"/") {
		return glob
	}
	root := Root(t)
	if root == "" {
		return ""
	}
	return filepath.Base(root) + strings.TrimPrefix(glob, dirName)
}

func under(root, p string) (string, bool) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	r, err := filepath.Rel(root, abs)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	if r == "." {
		return dirName, true
	}
	return dirName + "/" + filepath.ToSlash(r), true
}

func Files(t testing.TB) []string {
	t.Helper()
	root := Root(t)
	if root == "" {
		return nil
	}
	args := []string{"ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "."}
	if out, err := gittest.Command(t, root, "rev-parse", "--is-inside-work-tree").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		gitDir := filepath.Join(t.TempDir(), "git")
		if out, err := gittest.Command(t, root, "init", "-q", "--bare", gitDir).CombinedOutput(); err != nil {
			t.Fatalf("git init to list %s: %v\n%s", root, err, out)
			return nil
		}
		args = append([]string{"--git-dir=" + gitDir, "--work-tree=" + root}, args...)
	}
	out, err := gittest.Command(t, root, args...).Output()
	if err != nil {
		t.Fatalf("git ls-files in %s: %v", root, err)
		return nil
	}
	var names []string
	for _, name := range bytes.Split(out, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		rel := string(name)
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			t.Fatalf("git ls-files in %s listed %s, which is outside the substrate", root, rel)
			return nil
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			continue
		}
		names = append(names, dirName+"/"+rel)
	}
	sort.Strings(names)
	return names
}

func Glob(t testing.TB, pattern string) []string {
	t.Helper()
	clean := path.Clean(filepath.ToSlash(pattern))
	rest, ok := strings.CutPrefix(clean, dirName+"/")
	if !ok || !filepath.IsLocal(filepath.FromSlash(rest)) {
		t.Fatalf("%s is not a pattern inside the substrate", pattern)
		return nil
	}
	root := Root(t)
	if root == "" {
		return nil
	}
	matches := []string{root}
	for _, seg := range strings.Split(rest, "/") {
		if _, err := path.Match(seg, ""); err != nil {
			t.Fatalf("bad pattern %s: %v", pattern, err)
			return nil
		}
		var next []string
		for _, dir := range matches {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if ok, _ := path.Match(seg, e.Name()); ok {
					next = append(next, filepath.Join(dir, e.Name()))
				}
			}
		}
		matches = next
	}
	sort.Strings(matches)
	return matches
}
