package substratetest

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const Env = "SATELLE_SUBSTRATE"

const dirName = ".satelle"

type overlayKey struct {
	tb     testing.TB
	part   string
	shared string
}

var (
	overlayMu     sync.Mutex
	overlayDirs   = map[overlayKey]string{}
	skillPathPat  = regexp.MustCompile(`skills/([A-Za-z0-9_-]+)(?:\.md|/SKILL\.md)`)
	validSkillPat = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
)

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

func isRegularFile(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

func sharedOfPart(partDir string) string {
	if filepath.Base(filepath.Dir(partDir)) != "repos" {
		return ""
	}
	shared := filepath.Dir(filepath.Dir(partDir))
	if isRegularFile(filepath.Join(shared, "repos.toml")) && isRegularFile(filepath.Join(shared, "satelle.toml")) {
		return shared
	}
	return ""
}

func rootAndShared(t testing.TB) (root, partDir, shared string) {
	t.Helper()
	module := ModuleRoot(t)
	if module == "" {
		return "", "", ""
	}
	dir, skip, err := resolve(os.Getenv(Env), module)
	if err != nil {
		t.Fatal(err)
		return "", "", ""
	}
	if skip != "" {
		t.Skip(skip)
		return "", "", ""
	}
	shared = sharedOfPart(dir)
	if shared == "" {
		return dir, dir, ""
	}
	key := overlayKey{tb: t, part: dir, shared: shared}
	overlayMu.Lock()
	cached := overlayDirs[key]
	overlayMu.Unlock()
	if cached != "" {
		return cached, dir, shared
	}
	base, err := resolved(t.TempDir())
	if err != nil {
		t.Fatal(err)
		return "", "", ""
	}
	dst := filepath.Join(base, filepath.Base(dir))
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
		return "", "", ""
	}
	materializeOverlay(t, module, dir, shared, dst)
	overlayMu.Lock()
	overlayDirs[key] = dst
	overlayMu.Unlock()
	t.Cleanup(func() {
		overlayMu.Lock()
		delete(overlayDirs, key)
		overlayMu.Unlock()
	})
	return dst, dir, shared
}

func IsPart(t testing.TB) bool {
	t.Helper()
	_, _, shared := rootAndShared(t)
	return shared != ""
}

func Root(t testing.TB) string {
	t.Helper()
	root, _, _ := rootAndShared(t)
	return root
}

func isSharedFallbackPath(rest string) bool {
	return rest == "constitution.md" || strings.HasPrefix(rest, "principles/") || strings.HasPrefix(rest, "skills/")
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
		root, _, shared := rootAndShared(t)
		if root == "" {
			return ""
		}
		p := filepath.Join(root, filepath.FromSlash(rest))
		if shared != "" && isSharedFallbackPath(rest) {
			if _, err := os.Lstat(p); os.IsNotExist(err) {
				sp := filepath.Join(shared, filepath.FromSlash(rest))
				if _, serr := os.Lstat(sp); serr == nil {
					if realSp, rerr := filepath.EvalSymlinks(sp); rerr == nil && containedIn(shared, realSp) {
						return sp
					}
				}
			}
		}
		return p
	}
	return filepath.Join(ModuleRoot(t), filepath.FromSlash(clean))
}

func Rel(t testing.TB, p string) string {
	t.Helper()
	root, partDir, shared := rootAndShared(t)
	if root == "" {
		return ""
	}
	candidates := []string{root}
	if partDir != "" && partDir != root {
		candidates = append(candidates, partDir)
	}
	if shared != "" {
		candidates = append(candidates, shared)
	}
	real, realErr := filepath.EvalSymlinks(p)
	for _, base := range candidates {
		if r, ok := under(base, p); ok {
			return r
		}
		if realErr == nil {
			if r, ok := under(base, real); ok {
				return r
			}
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

func listDirFiles(t testing.TB, root string) []string {
	t.Helper()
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
		names = append(names, rel)
	}
	sort.Strings(names)
	return names
}

func Files(t testing.TB) []string {
	t.Helper()
	root := Root(t)
	if root == "" {
		return nil
	}
	rels := listDirFiles(t, root)
	names := make([]string, len(rels))
	for i, rel := range rels {
		names[i] = dirName + "/" + rel
	}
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

const familiesOpen = "FAMILIES='"

func OutsideFamilies(body string) (string, error) {
	start := -1
	for off := 0; off < len(body); {
		line, _, _ := strings.Cut(body[off:], "\n")
		if strings.HasPrefix(line, familiesOpen) {
			if start >= 0 {
				return "", fmt.Errorf("more than one line starts with %s", familiesOpen)
			}
			start = off + len(familiesOpen)
		}
		off += len(line) + 1
	}
	if start < 0 {
		return "", fmt.Errorf("no line starts with %s", familiesOpen)
	}
	end := strings.IndexByte(body[start:], '\'')
	if end < 0 {
		return "", fmt.Errorf("the %s table has no closing quote", familiesOpen)
	}
	return body[:start] + body[start+end:], nil
}

func MatchOutsideFamilies(a, b string) (bool, error) {
	x, err := OutsideFamilies(a)
	if err != nil {
		return false, err
	}
	y, err := OutsideFamilies(b)
	if err != nil {
		return false, err
	}
	return x == y, nil
}

func validSkillName(name string) bool {
	return name != "" && name != "README" && name != "testdata" && validSkillPat.MatchString(name)
}

func containedIn(base, target string) bool {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func hasNoSymlinkBetween(root, dir string) bool {
	if dir != root && !containedIn(root, dir) {
		return false
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	fi, err := os.Lstat(root)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return false
	}
	if rel == "." {
		return true
	}
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false
		}
	}
	return true
}

func mkdirSafe(root, dir string) bool {
	if !hasNoSymlinkBetween(root, dir) {
		return false
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, seg)
		if err := os.Mkdir(cur, 0o755); err != nil && !os.IsExist(err) {
			return false
		}
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false
		}
	}
	return true
}

func copyRegularFile(t testing.TB, dstRoot, srcRoot, src, dst string, perm fs.FileMode) {
	t.Helper()
	if !containedIn(srcRoot, src) || !containedIn(dstRoot, dst) {
		return
	}
	fi, err := os.Lstat(src)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return
	}
	if !hasNoSymlinkBetween(srcRoot, filepath.Dir(src)) {
		return
	}
	if realSrc, err := filepath.EvalSymlinks(src); err != nil || !containedIn(srcRoot, realSrc) {
		return
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		return
	}
	if !mkdirSafe(dstRoot, filepath.Dir(dst)) {
		return
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
		return
	}
	if err := os.WriteFile(dst, data, perm); err != nil {
		t.Fatal(err)
		return
	}
}

func copyDirRegularIfAbsent(t testing.TB, dstRoot, srcRoot, srcDir, dstDir string) {
	t.Helper()
	if !containedIn(srcRoot, srcDir) || !containedIn(dstRoot, dstDir) {
		return
	}
	if !hasNoSymlinkBetween(srcRoot, srcDir) {
		return
	}
	fi, err := os.Lstat(srcDir)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return
	}
	if _, err := os.Lstat(dstDir); err == nil {
		fiDst, lerr := os.Lstat(dstDir)
		if lerr != nil || fiDst.Mode()&os.ModeSymlink != 0 || !fiDst.IsDir() {
			return
		}
	}
	err = filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dstDir, rel)
		copyRegularFile(t, dstRoot, srcRoot, p, out, info.Mode().Perm())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func occupiedSkillEntries(skillsDir string) map[string]bool {
	out := map[string]bool{}
	ents, err := os.ReadDir(skillsDir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		name := e.Name()
		if name == "testdata" || name == "README.md" {
			continue
		}
		if base, ok := strings.CutSuffix(name, ".md"); ok && base != "" {
			out[base] = true
			continue
		}
		out[name] = true
	}
	return out
}

func existingSkillNames(skillsDir string) map[string]bool {
	out := map[string]bool{}
	ents, err := os.ReadDir(skillsDir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := e.Name()
		if !e.IsDir() && strings.HasSuffix(name, ".md") {
			base := strings.TrimSuffix(name, ".md")
			if validSkillName(base) {
				out[base] = true
			}
			continue
		}
		if e.IsDir() && validSkillName(name) && isRegularFile(filepath.Join(skillsDir, name, workflow.SkillFile)) {
			out[name] = true
		}
	}
	return out
}

func skillNameFromInject(entry string) string {
	clean := path.Clean(filepath.ToSlash(entry))
	clean = strings.TrimPrefix(clean, dirName+"/")
	rest, ok := strings.CutPrefix(clean, "skills/")
	if !ok {
		return ""
	}
	if name, ok := strings.CutSuffix(rest, "/"+workflow.SkillFile); ok && validSkillName(name) {
		return name
	}
	if name, ok := strings.CutSuffix(rest, ".md"); ok && validSkillName(name) {
		return name
	}
	return ""
}

func scanSkillRefs(text string) []string {
	var out []string
	for _, m := range skillPathPat.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func collectSeedSkills(t testing.TB, module, dst string) []string {
	t.Helper()
	var seeds []string
	if wfDir := filepath.Join(dst, "workflows"); isDir(wfDir) {
		if wfs, err := workflow.Load(wfDir); err == nil {
			for _, w := range wfs {
				seeds = append(seeds, w.SkillNames()...)
			}
		}
	}
	if docPath := filepath.Join(dst, "doctor.toml"); isRegularFile(docPath) {
		var doc struct {
			Check []struct {
				Skill string
			}
		}
		if _, err := workflow.Decode(docPath, &doc); err == nil {
			for _, ch := range doc.Check {
				if ch.Skill != "" {
					seeds = append(seeds, ch.Skill)
				}
			}
		}
	}
	if satPath := filepath.Join(dst, "satelle.toml"); isRegularFile(satPath) {
		var cfg struct {
			Hook struct {
				Inject []string
			}
		}
		if _, err := workflow.Decode(satPath, &cfg); err == nil {
			for _, entry := range cfg.Hook.Inject {
				if name := skillNameFromInject(entry); name != "" {
					seeds = append(seeds, name)
				}
			}
		}
	}
	if packs, _, err := workflow.LoadPacks(filepath.Join(dst, "skills")); err == nil {
		for entry, pk := range packs {
			seeds = append(seeds, entry)
			seeds = append(seeds, pk.Skills...)
		}
	}
	for name := range existingSkillNames(filepath.Join(module, "internal", "kernel", "template", "skills")) {
		seeds = append(seeds, name)
	}
	seeds = append(seeds, scanDirSkillRefs(dst)...)
	return seeds
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func scanDirSkillRefs(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.TrimPrefix(filepath.Ext(p), ".")
		if ext != "md" && ext != "toml" && ext != "sh" {
			return nil
		}
		if b, err := os.ReadFile(p); err == nil {
			out = append(out, scanSkillRefs(string(b))...)
		}
		return nil
	})
	return out
}

func materializeOverlay(t testing.TB, module, partDir, shared, dst string) {
	t.Helper()
	for _, rel := range listDirFiles(t, partDir) {
		src := filepath.Join(partDir, filepath.FromSlash(rel))
		out := filepath.Join(dst, filepath.FromSlash(rel))
		fi, err := os.Lstat(src)
		if err != nil {
			t.Fatal(err)
			return
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			continue
		}
		copyRegularFile(t, dst, partDir, src, out, fi.Mode().Perm())
	}

	constFile := filepath.Join(shared, "constitution.md")
	dstConst := filepath.Join(dst, "constitution.md")
	if _, err := os.Lstat(dstConst); os.IsNotExist(err) {
		if fi, err := os.Lstat(constFile); err == nil && fi.Mode().IsRegular() {
			copyRegularFile(t, dst, shared, constFile, dstConst, fi.Mode().Perm())
		}
	}

	copyDirRegularIfAbsent(t, dst, shared, filepath.Join(shared, "principles"), filepath.Join(dst, "principles"))

	readmeSrc := filepath.Join(shared, "skills", "README.md")
	readmeDst := filepath.Join(dst, "skills", "README.md")
	if _, err := os.Lstat(readmeDst); os.IsNotExist(err) {
		if fi, err := os.Lstat(readmeSrc); err == nil && fi.Mode().IsRegular() {
			copyRegularFile(t, dst, shared, readmeSrc, readmeDst, fi.Mode().Perm())
		}
	}

	partSkills := occupiedSkillEntries(filepath.Join(partDir, "skills"))
	for k := range occupiedSkillEntries(filepath.Join(dst, "skills")) {
		partSkills[k] = true
	}
	sharedSkillsDir := filepath.Join(shared, "skills")
	dstSkillsDir := filepath.Join(dst, "skills")
	sharedPacks, _, _ := workflow.LoadPacks(sharedSkillsDir)
	packEntries := make([]string, 0, len(sharedPacks))
	for entry := range sharedPacks {
		if validSkillName(entry) {
			packEntries = append(packEntries, entry)
		}
	}
	sort.Strings(packEntries)

	visited := map[string]bool{}
	var queue []string
	enqueue := func(names ...string) {
		for _, name := range names {
			if validSkillName(name) && !visited[name] {
				visited[name] = true
				queue = append(queue, name)
			}
		}
	}
	enqueue(collectSeedSkills(t, module, dst)...)

	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, entry := range packEntries {
			pk := sharedPacks[entry]
			if entry == name || slices.Contains(pk.Skills, name) {
				enqueue(entry)
				enqueue(pk.Skills...)
			}
		}
		if partSkills[name] {
			continue
		}
		flatSrc := filepath.Join(sharedSkillsDir, name+".md")
		flatDst := filepath.Join(dstSkillsDir, name+".md")
		if containedIn(sharedSkillsDir, flatSrc) && containedIn(dstSkillsDir, flatDst) {
			if fi, err := os.Lstat(flatSrc); err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.Mode().IsRegular() {
				copyRegularFile(t, dst, shared, flatSrc, flatDst, fi.Mode().Perm())
				if hasNoSymlinkBetween(shared, filepath.Dir(flatSrc)) {
					if b, err := os.ReadFile(flatSrc); err == nil {
						enqueue(scanSkillRefs(string(b))...)
					}
				}
				continue
			}
		}
		dirSkillSrc := filepath.Join(sharedSkillsDir, name)
		dirSkillDst := filepath.Join(dstSkillsDir, name)
		if containedIn(sharedSkillsDir, dirSkillSrc) && containedIn(dstSkillsDir, dirSkillDst) {
			if fi, err := os.Lstat(dirSkillSrc); err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir() && isRegularFile(filepath.Join(dirSkillSrc, workflow.SkillFile)) {
				copyDirRegularIfAbsent(t, dst, shared, dirSkillSrc, dirSkillDst)
				enqueue(scanDirSkillRefs(dirSkillSrc)...)
			}
		}
	}
}
