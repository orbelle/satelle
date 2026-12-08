//go:build unix

package cli

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
)

const provOrigin = "https://example.test/o/r"

type provFix struct {
	ctl       string
	bare      string
	src       string
	path      string
	log       string
	wrap      string
	settings  string
	parentEnv []string
}

func provisionFixture(t *testing.T) *provFix {
	t.Helper()
	f := &provFix{ctl: isolate(t)}
	noTempRoots(t)
	must(t, "init")
	writePlanWorkflow(t, f.ctl)
	f.settings = readFileString(t, filepath.Join(f.ctl, ".satelle", "satelle.toml"))
	f.src = canonical(t.TempDir())
	gittest.Git(t, f.src, "init", "-q", "-b", "main")
	provCommit(t, f.src, "one", map[string]string{"src/a": "a\n", "src/locked.txt": "l1\n", ".satelle/x": "x\n", ".claude/y": "y\n"})
	f.bare = filepath.Join(canonical(t.TempDir()), "r.git")
	gittest.Git(t, "", "clone", "-q", "--bare", f.src, f.bare)
	gittest.Git(t, f.src, "remote", "add", "origin", f.bare)
	gittest.Git(t, f.src, "fetch", "-q", "origin")
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "[url \""+f.bare+"\"]\n\tinsteadOf = "+provOrigin+"\n")
	writeFile(t, filepath.Join(f.ctl, ".satelle", "repos.toml"),
		"[repos.r]\norigin = \""+provOrigin+"\"\n[repos.b]\norigin = \"https://example.test/o/b\"\n[repos.q]\norigin = \"https://example.test/o/q\"\n")
	f.path = filepath.Join(canonical(t.TempDir()), "absent", "r")
	f.mapping(t, "r", f.path)
	f.configure(t, nil, []string{".satelle/", ".claude/"})
	f.log = filepath.Join(canonical(t.TempDir()), "git.log")
	f.wrap = canonical(t.TempDir())
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(f.wrap, "git"), "#!/bin/sh\n{\nprintf '%s\\n' \"--- $*\"\nenv | sed 's/^/  /'\n} >> '"+f.log+"'\nexec '"+real+"' \"$@\"\n")
	must(t, "validate")
	return f
}

func (f *provFix) mapping(t *testing.T, pairs ...string) {
	t.Helper()
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		b.WriteString("[repos." + pairs[i] + "]\npath = \"" + pairs[i+1] + "\"\n")
	}
	writeFile(t, filepath.Join(f.ctl, ".satelle", "repos.local.toml"), b.String())
}

func tomlList(v []string) string {
	q := make([]string, len(v))
	for i, s := range v {
		q[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

var lockedLine = regexp.MustCompile(`(?m)^locked_paths = .*$`)

func (f *provFix) configure(t *testing.T, locked, exclude []string) {
	t.Helper()
	body := lockedLine.ReplaceAllString(f.settings, "locked_paths = "+tomlList(locked))
	writeFile(t, filepath.Join(f.ctl, ".satelle", "satelle.toml"), body+"\n[repo]\nprovision_exclude = "+tomlList(exclude)+"\n")
}

func provCommit(t *testing.T, dir, msg string, files map[string]string) string {
	t.Helper()
	for rel, body := range files {
		writeFile(t, filepath.Join(dir, rel), body)
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", msg)
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

func (f *provFix) push(t *testing.T, files map[string]string) string {
	t.Helper()
	head := provCommit(t, f.src, "up", files)
	gittest.Git(t, f.src, "push", "-q", "origin", "HEAD:refs/heads/main")
	return head
}

type gitCall struct {
	argv string
	env  []string
}

func (c gitCall) has(word string) bool { return slices.Contains(strings.Fields(c.argv), word) }

func (c gitCall) envHas(prefix string) bool {
	for _, kv := range c.env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

type provRun struct {
	out    string
	err    error
	calls  []gitCall
	lines  []string
	judged []string
}

var gitWrites = []string{"clone", "fetch", "checkout", "reset", "sparse-checkout"}

func (p provRun) writes() []gitCall {
	var out []gitCall
	for _, c := range p.calls {
		for _, w := range gitWrites {
			if c.has(w) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

func (p provRun) wrote(word string) bool {
	for _, c := range p.writes() {
		if c.has(word) {
			return true
		}
	}
	return false
}

func (f *provFix) provision(t *testing.T, name string, args ...string) provRun {
	t.Helper()
	if err := os.WriteFile(f.log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	prev := os.Getenv("PATH")
	os.Setenv("PATH", f.wrap+string(os.PathListSeparator)+prev)
	for _, kv := range f.parentEnv {
		k, v, _ := strings.Cut(kv, "=")
		old, had := os.LookupEnv(k)
		os.Setenv(k, v)
		defer func() {
			if had {
				os.Setenv(k, old)
			} else {
				os.Unsetenv(k)
			}
		}()
	}
	provisionJudgeHook = func(p string) {
		_, err := os.Lstat(p)
		fh, ferr := os.OpenFile(f.log, os.O_APPEND|os.O_WRONLY, 0)
		if ferr != nil {
			t.Error(ferr)
			return
		}
		defer fh.Close()
		fh.WriteString("judge " + p + " " + strconv.FormatBool(err == nil) + "\n")
	}
	out, err := run(t, "", append([]string{"repo", "provision", name}, args...)...)
	provisionJudgeHook = nil
	os.Setenv("PATH", prev)
	var res provRun
	res.out, res.err = out, err
	for _, line := range strings.Split(readFileString(t, f.log), "\n") {
		switch {
		case strings.HasPrefix(line, "--- "):
			res.calls = append(res.calls, gitCall{argv: line[4:]})
			res.lines = append(res.lines, line)
		case strings.HasPrefix(line, "  ") && len(res.calls) > 0:
			c := &res.calls[len(res.calls)-1]
			c.env = append(c.env, line[2:])
		case strings.HasPrefix(line, "judge "):
			res.lines = append(res.lines, line)
			res.judged = append(res.judged, line[len("judge "):])
		}
	}
	return res
}

func (p provRun) mustFail(t *testing.T, want ...string) {
	t.Helper()
	if p.err == nil {
		t.Fatalf("provision succeeded, want a refusal:\n%s", p.out)
	}
	for _, w := range want {
		if !strings.Contains(p.err.Error(), w) {
			t.Errorf("refusal lacks %q: %v", w, p.err)
		}
	}
}

func (p provRun) mustSucceed(t *testing.T) {
	t.Helper()
	if p.err != nil {
		t.Fatalf("provision: %v\n%s", p.err, p.out)
	}
}

func absent(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists: %v", p, err)
	}
}

func present(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err != nil {
		t.Errorf("%s: %v", p, err)
	}
}

func revParse(t *testing.T, dir, rev string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", rev))
}

func sparseList(t *testing.T, dir string) []string {
	t.Helper()
	return strings.Fields(gittest.Git(t, dir, "sparse-checkout", "list"))
}

func (f *provFix) cloned(t *testing.T) string {
	t.Helper()
	id := seatOnTarget(t, "r", "st-build")
	f.provision(t, "r", "--session", "s-1").mustSucceed(t)
	return id
}

func provItemChange(t *testing.T, id string) (string, error) {
	t.Helper()
	k, _, err := openKernel()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	events, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	checkout := ""
	for _, s := range item.FoldSeats(events) {
		if s.Session == "s-1" {
			checkout = s.Checkout
		}
	}
	_, _, err = k.ItemChange(id)
	return checkout, err
}

func TestRepoProvisionFromRealSeatOnAbsentCheckout(t *testing.T) {
	f := provisionFixture(t)
	absent(t, filepath.Dir(f.path))
	id := seatOnTarget(t, "r", "st-build")
	absent(t, filepath.Dir(f.path))
	checkout, err := provItemChange(t, id)
	if checkout != hook.CanonicalPath(f.path) {
		t.Errorf("the seat recorded checkout %q, want %q", checkout, hook.CanonicalPath(f.path))
	}
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("a change read before the clone: %v, want the missing-checkout refusal", err)
	}
	res := f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	if got, want := revParse(t, f.path, "HEAD"), revParse(t, f.bare, "main"); got != want {
		t.Errorf("HEAD %s, want the origin's main %s", got, want)
	}
	if _, err := provItemChange(t, id); err != nil {
		t.Errorf("a change read after the clone: %v", err)
	}
}

func provSeats(t *testing.T, id string) (seats []item.Seat, bound int) {
	t.Helper()
	k, _, err := openKernel()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	events, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == item.KindSeatBound {
			bound++
		}
	}
	return item.FoldSeats(events), bound
}

func TestRepoProvisionCloneRecordsTheSeatBase(t *testing.T) {
	f := provisionFixture(t)
	absent(t, filepath.Dir(f.path))
	id := seatOnTarget(t, "r", "st-build")
	res := f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	if !strings.Contains(res.out, "based at origin/main") {
		t.Errorf("provision output does not name the recorded base:\n%s", res.out)
	}
	want := revParse(t, f.bare, "main")
	seats, _ := provSeats(t, id)
	var got item.Seat
	for _, s := range seats {
		if s.Session == "s-1" {
			got = s
		}
	}
	if got.Base != want || got.BaseRef != "origin/main" || got.Checkout != hook.CanonicalPath(f.path) {
		t.Fatalf("seat after the clone %+v, want base %s at origin/main on %s", got, want, hook.CanonicalPath(f.path))
	}
	writeFile(t, filepath.Join(f.path, "later.txt"), "later\n")
	gittest.Git(t, f.path, "add", "--", "later.txt")
	gittest.Git(t, f.path, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "later")
	k, _, err := openKernel()
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := k.ItemChange(id)
	k.Close()
	if err != nil || d.Base != want || !slices.Contains(d.Paths, "later.txt") {
		t.Fatalf("ItemChange %+v, %v; want base %s listing later.txt", d, err, want)
	}
	var diff struct {
		Base  string
		Paths []string
	}
	if err := json.Unmarshal([]byte(must(t, "story", "diff", id, "--json")), &diff); err != nil {
		t.Fatal(err)
	}
	if diff.Base != want || !slices.Equal(diff.Paths, []string{"later.txt"}) {
		t.Errorf("story diff %+v, want base %s and later.txt", diff, want)
	}
}

func TestRepoProvisionCloneKeepsAnEarlierBase(t *testing.T) {
	f := provisionFixture(t)
	id := f.cloned(t)
	earlier := revParse(t, f.bare, "main")
	must(t, "story", "release", id, "--session", "s-1")
	if err := os.RemoveAll(f.path); err != nil {
		t.Fatal(err)
	}
	f.push(t, map[string]string{"src/b": "b\n"})
	if revParse(t, f.bare, "main") == earlier {
		t.Fatal("the origin's main did not move")
	}
	must(t, "story", "seat", id, "--session", "s-1")
	_, before := provSeats(t, id)
	f.provision(t, "r", "--session", "s-1").mustSucceed(t)
	if _, after := provSeats(t, id); after != before {
		t.Errorf("a clone re-bound %d seats of an item that already had a base", after-before)
	}
	k, _, err := openKernel()
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := k.ItemChange(id)
	k.Close()
	if err != nil || d.Base != earlier {
		t.Fatalf("ItemChange %+v, %v; want the earlier base %s kept", d, err, earlier)
	}
}

func TestRepoProvisionRefreshLeavesSeatBases(t *testing.T) {
	f := provisionFixture(t)
	id := f.cloned(t)
	_, before := provSeats(t, id)
	f.provision(t, "r", "--session", "s-1").mustSucceed(t)
	if _, after := provSeats(t, id); after != before {
		t.Errorf("a refresh bound %d seats, want none (%d before, %d after)", after-before, before, after)
	}
}

func TestRepoProvisionRefusesPathOtherThanTheSeatRecorded(t *testing.T) {
	t.Run("clone", func(t *testing.T) {
		f := provisionFixture(t)
		seatOnTarget(t, "r", "st-build")
		real := filepath.Join(canonical(t.TempDir()), "real")
		if err := os.MkdirAll(real, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Dir(f.path)); err != nil {
			t.Fatal(err)
		}
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "recorded its checkout as "+f.path)
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused provision ran git writes: %+v", w)
		}
		absent(t, filepath.Join(real, "r"))
	})
	t.Run("refresh", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		moved := filepath.Join(canonical(t.TempDir()), "moved")
		if err := os.Rename(filepath.Dir(f.path), moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, filepath.Dir(f.path)); err != nil {
			t.Fatal(err)
		}
		before := revParse(t, filepath.Join(moved, "r"), "HEAD")
		f.push(t, map[string]string{"src/a": "a2\n"})
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "recorded its checkout as "+f.path)
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused provision ran git writes: %+v", w)
		}
		if after := revParse(t, filepath.Join(moved, "r"), "HEAD"); after != before {
			t.Errorf("HEAD moved %s -> %s", before, after)
		}
	})
}

func TestRepoProvisionRefreshRefusesSymlinkInsideGitDir(t *testing.T) {
	for _, rel := range []string{filepath.Join("refs", "heads"), "refs", "logs"} {
		t.Run(rel, func(t *testing.T) {
			f := provisionFixture(t)
			f.cloned(t)
			other := filepath.Join(canonical(t.TempDir()), "other")
			gittest.Git(t, "", "clone", "-q", f.bare, other)
			gittest.Git(t, other, "commit", "-q", "--allow-empty", "-m", "local")
			link := filepath.Join(f.path, ".git", rel)
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(other, ".git", rel), link); err != nil {
				t.Fatal(err)
			}
			before := refsOf(t, other)
			f.push(t, map[string]string{"src/a": "a2\n"})
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, "has a symlink inside its .git", "re-provision into a fresh path")
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused refresh ran git writes: %+v", w)
			}
			if after := refsOf(t, other); after != before {
				t.Errorf("the other repository's refs changed: %s -> %s", before, after)
			}
		})
	}
}

func TestProvisionIgnoresCheckoutLocalTrace2(t *testing.T) {
	f := provisionFixture(t)
	f.cloned(t)
	out := canonical(t.TempDir())
	targets := []string{filepath.Join(out, "included")}
	for _, k := range []string{"normalTarget", "perfTarget", "eventTarget"} {
		targets = append(targets, filepath.Join(out, k))
		gittest.Git(t, f.path, "config", "--local", "trace2."+k, filepath.Join(out, k))
	}
	inc := filepath.Join(canonical(t.TempDir()), "inc.cfg")
	writeFile(t, inc, "[trace2]\n\tnormalTarget = "+filepath.Join(out, "included")+"\n")
	gittest.Git(t, f.path, "config", "--local", "include.path", inc)
	f.push(t, map[string]string{"src/a": "a2\n"})
	res := f.provision(t, "r", "--session", "s-1")
	res.mustFail(t, "trace2.normaltarget", "trace2.perftarget", "trace2.eventtarget", "include.path")
	if w := res.writes(); len(w) > 0 {
		t.Errorf("a refused refresh ran git writes: %+v", w)
	}
	for _, p := range targets {
		absent(t, p)
	}
}

func TestRepoProvisionClonesSparseAtBase(t *testing.T) {
	f := provisionFixture(t)
	seatOnTarget(t, "r", "st-build")
	absent(t, f.path)
	res := f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	if !strings.Contains(res.out, "cloned r to "+f.path+" at main") {
		t.Errorf("output:\n%s", res.out)
	}
	if b := strings.TrimSpace(gittest.Git(t, f.path, "symbolic-ref", "--short", "HEAD")); b != "main" {
		t.Errorf("branch %q, want main", b)
	}
	if got, want := revParse(t, f.path, "HEAD"), revParse(t, f.bare, "main"); got != want {
		t.Errorf("HEAD %s, want the origin's main %s", got, want)
	}
	present(t, filepath.Join(f.path, "src", "a"))
	absent(t, filepath.Join(f.path, ".satelle"))
	absent(t, filepath.Join(f.path, ".claude"))
	if s := gittest.Git(t, f.path, "status", "--porcelain"); strings.TrimSpace(s) != "" {
		t.Errorf("status:\n%s", s)
	}
	if got := sparseList(t, f.path); !slices.Equal(got, []string{"/*", "!/.satelle/", "!/.claude/"}) {
		t.Errorf("sparse-checkout list %q", got)
	}
}

func lineIndex(lines []string, match func(string) bool) int {
	for i, l := range lines {
		if match(l) {
			return i
		}
	}
	return -1
}

func lastIndex(lines []string, match func(string) bool) int {
	last := -1
	for i, l := range lines {
		if match(l) {
			last = i
		}
	}
	return last
}

func isJudge(l string) bool { return strings.HasPrefix(l, "judge ") }

func callWith(word string) func(string) bool {
	return func(l string) bool {
		return strings.HasPrefix(l, "--- ") && slices.Contains(strings.Fields(l[4:]), word)
	}
}

func judgedPaths(res provRun) []string {
	var out []string
	for _, j := range res.judged {
		p, _, _ := strings.Cut(j, " ")
		out = append(out, p)
	}
	return out
}

func TestRepoProvisionCloneJudgesBeforeMaterialising(t *testing.T) {
	t.Run("allowed", func(t *testing.T) {
		f := provisionFixture(t)
		seatOnTarget(t, "r", "st-build")
		res := f.provision(t, "r", "--session", "s-1")
		res.mustSucceed(t)
		clone := lineIndex(res.lines, callWith("clone"))
		if clone < 0 || !strings.Contains(res.lines[clone], "--no-checkout") {
			t.Fatalf("no --no-checkout clone logged: %q", res.lines)
		}
		filesJudgedAbsent(t, f, res)
		if first := lineIndex(res.lines, isJudge); first < 0 || first > clone || res.lines[first] != "judge "+f.path+" false" {
			t.Errorf("the checkout path was not judged before the clone: %q", res.lines)
		}
		lastJudge := lastIndex(res.lines, isJudge)
		for _, w := range []string{"sparse-checkout", "checkout"} {
			if i := lineIndex(res.lines, callWith(w)); i < lastJudge {
				t.Errorf("%s ran at %d, before the last judged path at %d", w, i, lastJudge)
			}
		}
		want := []string{f.path, f.path, f.path + "/src/a", f.path + "/src/locked.txt"}
		if got := judgedPaths(res); !slices.Equal(got, want) {
			t.Errorf("judged %q, want the checkout before git runs, again once cloned, and every kept file %q", got, want)
		}
	})
	t.Run("locked", func(t *testing.T) {
		f := provisionFixture(t)
		f.configure(t, []string{"src/locked.txt"}, []string{".satelle/", ".claude/"})
		seatOnTarget(t, "r", "st-build")
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "src/locked.txt is a locked path")
		if res.wrote("sparse-checkout") || res.wrote("checkout") {
			t.Errorf("a refused clone reached the checkout: %q", res.lines)
		}
		filesJudgedAbsent(t, f, res)
		absent(t, filepath.Dir(f.path))
	})
}

func filesJudgedAbsent(t *testing.T, f *provFix, res provRun) {
	t.Helper()
	for _, j := range res.judged {
		if p, _, _ := strings.Cut(j, " "); p != f.path && !strings.HasSuffix(j, " false") {
			t.Errorf("judged %s while it was on disk", j)
		}
	}
}

func TestRepoProvisionNeedsTreeSeatOnThatRepo(t *testing.T) {
	refused := func(t *testing.T, f *provFix, res provRun, want ...string) {
		t.Helper()
		res.mustFail(t, want...)
		absent(t, f.path)
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused provision ran git writes: %+v", w)
		}
	}
	t.Run("no session", func(t *testing.T) {
		f := provisionFixture(t)
		seatOnTarget(t, "r", "st-build")
		refused(t, f, f.provision(t, "r"), "needs a seat", "no session id")
	})
	t.Run("attach-only seat", func(t *testing.T) {
		f := provisionFixture(t)
		id := seatOnTarget(t, "r", "st-plan")
		refused(t, f, f.provision(t, "r", "--session", "s-1"), id, "st-plan", "attachment")
	})
	t.Run("tree seat on another repository", func(t *testing.T) {
		f := provisionFixture(t)
		b := checkoutWith(t, "https://example.test/o/b")
		f.mapping(t, "r", f.path, "b", b)
		seatOnTarget(t, "b", "st-build")
		refused(t, f, f.provision(t, "r", "--session", "s-1"), "targets repo r")
	})
	t.Run("tree seat on that repository", func(t *testing.T) {
		f := provisionFixture(t)
		seatOnTarget(t, "r", "st-build")
		f.provision(t, "r", "--session", "s-1").mustSucceed(t)
		present(t, filepath.Join(f.path, "src", "a"))
	})
}

func TestRepoProvisionRefusesWhileSessionHasProblemSeat(t *testing.T) {
	cases := map[string]struct {
		seatOther func(t *testing.T, f *provFix) string
		want      string
	}{
		"unregistered": {func(t *testing.T, f *provFix) string {
			q := checkoutWith(t, "https://example.test/o/q")
			f.mapping(t, "r", f.path, "q", q)
			id := seatOnTarget(t, "q", "st-build")
			writeFile(t, filepath.Join(f.ctl, ".satelle", "repos.toml"), "[repos.r]\norigin = \""+provOrigin+"\"\n[repos.b]\norigin = \"https://example.test/o/b\"\n")
			f.mapping(t, "r", f.path)
			return id
		}, "not registered"},
		"unmapped": {func(t *testing.T, f *provFix) string {
			b := checkoutWith(t, "https://example.test/o/b")
			f.mapping(t, "r", f.path, "b", b)
			id := seatOnTarget(t, "b", "st-build")
			f.mapping(t, "r", f.path)
			return id
		}, "no local checkout mapped"},
		"origin mismatch": {func(t *testing.T, f *provFix) string {
			b := checkoutWith(t, "https://example.test/o/b")
			f.mapping(t, "r", f.path, "b", b)
			id := seatOnTarget(t, "b", "st-build")
			gittest.Git(t, b, "remote", "set-url", "origin", "https://example.test/o/other")
			return id
		}, "has origin"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := provisionFixture(t)
			seatOnTarget(t, "r", "st-build")
			other := c.seatOther(t, f)
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, other, c.want, "No path is editable from this session")
			absent(t, f.path)
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused provision ran git writes: %+v", w)
			}
		})
	}
	t.Run("refresh", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		b := checkoutWith(t, "https://example.test/o/b")
		f.mapping(t, "r", f.path, "b", b)
		other := seatOnTarget(t, "b", "st-build")
		f.mapping(t, "r", f.path)
		head, remote := revParse(t, f.path, "HEAD"), revParse(t, f.path, "origin/main")
		f.push(t, map[string]string{"src/a": "a2\n"})
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, other, "no local checkout mapped")
		if res.wrote("fetch") {
			t.Error("a refused refresh fetched")
		}
		if revParse(t, f.path, "HEAD") != head || revParse(t, f.path, "origin/main") != remote || readFileString(t, filepath.Join(f.path, "src", "a")) != "a\n" {
			t.Error("a refused refresh changed the checkout")
		}
	})
}

func TestRepoProvisionRefusesAttachOnlySeatAtCheckout(t *testing.T) {
	f := provisionFixture(t)
	f.cloned(t)
	seatOnTarget(t, "r", "st-build")
	held := seatOnTargetAt(t, "r", "st-plan", "s-1", "local:"+f.path)
	head, remote := revParse(t, f.path, "HEAD"), revParse(t, f.path, "origin/main")
	f.push(t, map[string]string{"src/a": "a2\n"})
	res := f.provision(t, "r", "--session", "s-1")
	res.mustFail(t, held, "st-plan", "attachment")
	if res.wrote("fetch") || res.wrote("reset") {
		t.Error("a refused refresh fetched or reset")
	}
	if revParse(t, f.path, "HEAD") != head || revParse(t, f.path, "origin/main") != remote || readFileString(t, filepath.Join(f.path, "src", "a")) != "a\n" {
		t.Error("a refused refresh changed the checkout")
	}
}

func TestRepoProvisionCloneRefusesSplitSeat(t *testing.T) {
	f := provisionFixture(t)
	seatOnTarget(t, "r", "st-build")
	elsewhere := filepath.Join(canonical(t.TempDir()), "absent", "r")
	f.mapping(t, "r", elsewhere)
	split := seatOnTargetAt(t, "r", "st-build", "s-2", "")
	f.mapping(t, "r", f.path)
	must(t, "story", "seat", split, "--session", "s-1")
	res := f.provision(t, "r", "--session", "s-1")
	res.mustFail(t, split, f.path, elsewhere)
	absent(t, f.path)
	if w := res.writes(); len(w) > 0 {
		t.Errorf("a refused provision ran git writes: %+v", w)
	}
}

func TestRepoProvisionRefusesSharedCheckout(t *testing.T) {
	shared := func(t *testing.T) (*provFix, string) {
		f := provisionFixture(t)
		link := filepath.Join(canonical(t.TempDir()), "link")
		if err := os.Symlink(filepath.Dir(f.path), link); err != nil {
			t.Fatal(err)
		}
		f.mapping(t, "r", f.path, "b", filepath.Join(link, "r"))
		return f, link
	}
	runs := map[string]func(t *testing.T, f *provFix) string{
		"tree seat on r": func(t *testing.T, f *provFix) string {
			seatOnTarget(t, "r", "st-build")
			return "r"
		},
		"tree seat on b": func(t *testing.T, f *provFix) string {
			seatOnTarget(t, "b", "st-build")
			return "b"
		},
		"attach-only on b and tree on r": func(t *testing.T, f *provFix) string {
			seatOnTarget(t, "b", "st-plan")
			seatOnTarget(t, "r", "st-build")
			return "r"
		},
	}
	for name, seat := range runs {
		t.Run(name, func(t *testing.T) {
			f, _ := shared(t)
			target := seat(t, f)
			res := f.provision(t, target, "--session", "s-1")
			res.mustFail(t, "r", "b", "both mapped to "+f.path)
			absent(t, f.path)
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused provision ran git writes: %+v", w)
			}
		})
	}
}

func TestRepoProvisionRefusesPathInsideAnotherRepository(t *testing.T) {
	cases := map[string]func(t *testing.T, f *provFix) (path, want string){
		"under the control repository": func(t *testing.T, f *provFix) (string, string) {
			return filepath.Join(f.ctl, "vendor", "r"), "inside the control repository " + f.ctl
		},
		"the control repository's root": func(t *testing.T, f *provFix) (string, string) {
			return f.ctl, "inside the control repository " + f.ctl
		},
		"a linked worktree of the control repository": func(t *testing.T, f *provFix) (string, string) {
			wt := filepath.Join(canonical(t.TempDir()), "wt")
			gittest.Git(t, f.ctl, "worktree", "add", "-q", wt)
			return wt, "a worktree of the control repository " + f.ctl
		},
		"under another checkout": func(t *testing.T, f *provFix) (string, string) {
			other := checkoutWith(t, "")
			return filepath.Join(other, "nested", "r"), "inside the work tree " + other
		},
		"a subdirectory of another checkout": func(t *testing.T, f *provFix) (string, string) {
			other := checkoutWith(t, provOrigin)
			sub := filepath.Join(other, "sub")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			return sub, "inside the work tree " + other
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := provisionFixture(t)
			seatOnTarget(t, "r", "st-build")
			p, want := setup(t, f)
			_, existed := os.Lstat(p)
			f.mapping(t, "r", p)
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, want)
			if existed != nil {
				absent(t, p)
			}
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused provision ran git writes: %+v", w)
			}
		})
	}
}

func TestProvisionGateSameRepoIsSetAndUntrusted(t *testing.T) {
	f := provisionFixture(t)
	seatOnTarget(t, "r", "st-build")
	sep := filepath.Join(canonical(t.TempDir()), "sep")
	gittest.Git(t, "", "clone", "-q", f.bare, sep)
	wt := filepath.Join(canonical(t.TempDir()), "wt")
	gittest.Git(t, f.ctl, "worktree", "add", "-q", wt)
	t.Setenv("SATELLE_SESSION", "s-1")
	r, k, g, session, closeFn, err := editGate(false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	pg, err := provisionGate(r, k, g, session, "r", f.path, k.Repos.CheckoutOf("r", nil))
	if err != nil {
		t.Fatal(err)
	}
	if pg.SameRepo == nil {
		t.Fatal("the provision gate has no SameRepo, so it would fall back to the hook's inheriting read")
	}
	if err := os.WriteFile(f.log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", f.wrap+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_DIR", filepath.Join(f.ctl, ".git"))
	if pg.SameRepo(f.ctl, sep) {
		t.Error("SameRepo(control, a separate clone) = true under a parent GIT_DIR")
	}
	if !pg.SameRepo(f.ctl, wt) {
		t.Error("SameRepo(control, its linked worktree) = false")
	}
	n := 0
	for _, line := range strings.Split(readFileString(t, f.log), "\n") {
		switch {
		case strings.HasPrefix(line, "--- "):
			n++
			if !strings.Contains(line, "credential.helper=") {
				t.Errorf("a same-repo read without the untrusted pairs: %s", line)
			}
		case strings.HasPrefix(line, "  GIT_DIR="):
			t.Errorf("a same-repo read inherited %s", line)
		}
	}
	if n != 4 {
		t.Errorf("%d same-repo reads logged, want 4", n)
	}
}

func TestRepoProvisionHonoursLockedPaths(t *testing.T) {
	f := provisionFixture(t)
	f.configure(t, []string{"src/locked.txt", ".satelle/x"}, []string{".satelle/", ".claude/"})
	seatOnTarget(t, "r", "st-build")
	f.provision(t, "r", "--session", "s-1").mustFail(t, "src/locked.txt is a locked path")
	absent(t, f.path)
	f.configure(t, []string{".satelle/x"}, []string{".satelle/", ".claude/"})
	f.provision(t, "r", "--session", "s-1").mustSucceed(t)
	present(t, filepath.Join(f.path, "src", "locked.txt"))
	absent(t, filepath.Join(f.path, ".satelle"))
}

func TestRepoProvisionAlwaysCallsGateEdit(t *testing.T) {
	f := provisionFixture(t)
	f.configure(t, nil, []string{".satelle/", ".claude/"})
	seatOnTarget(t, "r", "st-build")
	res := f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	got := judgedPaths(res)
	for _, want := range []string{f.path, f.path + "/src/a", f.path + "/src/locked.txt"} {
		if !slices.Contains(got, want) {
			t.Errorf("the gate was not asked about %s: %q", want, got)
		}
	}
}

func (f *provFix) targetCalls(res provRun) []gitCall {
	var out []gitCall
	for _, c := range res.calls {
		if strings.Contains(c.argv, filepath.Dir(f.path)) || strings.Contains(c.argv, "credential.helper=") || c.has("check-ref-format") {
			out = append(out, c)
		}
	}
	return out
}

func TestRepoProvisionGitEnvScrubbed(t *testing.T) {
	f := provisionFixture(t)
	other := filepath.Join(canonical(t.TempDir()), "other.git")
	otherSrc := canonical(t.TempDir())
	gittest.Git(t, otherSrc, "init", "-q", "-b", "main")
	provCommit(t, otherSrc, "other", map[string]string{"other": "o\n"})
	gittest.Git(t, "", "clone", "-q", "--bare", otherSrc, other)
	f.parentEnv = []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url." + other + ".insteadOf", "GIT_CONFIG_VALUE_0=" + provOrigin,
		"GIT_DIR=" + filepath.Join(f.ctl, ".git"), "GIT_TRACE2=" + filepath.Join(f.ctl, "trace2.log"), "SATELLE_TEST_TOKEN=t0k", "GH_PASSWORD=pw"}
	untrusted := gitfacts.UntrustedTreeEnv()
	check := func(t *testing.T, res provRun) {
		t.Helper()
		calls := f.targetCalls(res)
		if len(calls) == 0 {
			t.Fatal("no target git child logged")
		}
		pinned := []string{"GIT_DIR=" + filepath.Join(f.path, ".git"), "GIT_COMMON_DIR=" + filepath.Join(f.path, ".git"), "GIT_WORK_TREE=" + f.path}
		for _, c := range calls {
			for _, bad := range []string{"SATELLE_TEST_TOKEN=", "GH_PASSWORD=", "GIT_TRACE2="} {
				if c.envHas(bad) {
					t.Errorf("%s inherited %s", c.argv, bad)
				}
			}
			unpinned := c.has("clone") || c.has("check-ref-format") || !slices.ContainsFunc(gitWrites, c.has)
			for _, want := range pinned {
				name, _, _ := strings.Cut(want, "=")
				for _, kv := range c.env {
					if strings.HasPrefix(kv, name+"=") && (unpinned || kv != want) {
						t.Errorf("%s carries %s", c.argv, kv)
					}
				}
				if !unpinned && !slices.Contains(c.env, want) {
					t.Errorf("write %s lacks the pin %s", c.argv, want)
				}
			}
			for _, kv := range c.env {
				if strings.Contains(kv, other) {
					t.Errorf("%s inherited the parent's %s", c.argv, kv)
				}
			}
		}
		for _, c := range res.writes() {
			for _, kv := range untrusted {
				if !slices.Contains(c.env, kv) {
					t.Errorf("write %s lacks %s", c.argv, kv)
				}
			}
			if !c.has("--no-recurse-submodules") && !c.has("sparse-checkout") {
				t.Errorf("write %s lacks --no-recurse-submodules", c.argv)
			}
		}
		for _, c := range calls {
			write := slices.ContainsFunc(gitWrites, c.has)
			if strings.Contains(c.argv, "-C "+f.path+" ") && !write && !strings.Contains(c.argv, "credential.helper=") {
				t.Errorf("a read of the checkout without the untrusted pairs: %s", c.argv)
			}
		}
	}
	seatOnTarget(t, "r", "st-build")
	res := f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	check(t, res)
	f.parentEnv = nil
	if got, want := revParse(t, f.path, "HEAD"), revParse(t, f.bare, "main"); got != want {
		t.Errorf("cloned %s, want the registered origin's main %s, not the parent's insteadOf", got, want)
	}
	f.push(t, map[string]string{"src/a": "a2\n"})
	f.parentEnv = []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url." + other + ".insteadOf", "GIT_CONFIG_VALUE_0=" + provOrigin,
		"GIT_DIR=" + filepath.Join(f.ctl, ".git"), "GIT_TRACE2=" + filepath.Join(f.ctl, "trace2.log"), "SATELLE_TEST_TOKEN=t0k", "GH_PASSWORD=pw"}
	res = f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	check(t, res)
	f.parentEnv = nil
	if got, want := revParse(t, f.path, "HEAD"), revParse(t, f.bare, "main"); got != want {
		t.Errorf("refreshed to %s, want %s", got, want)
	}
	wt := filepath.Join(canonical(t.TempDir()), "wt")
	gittest.Git(t, f.ctl, "worktree", "add", "-q", wt)
	f.mapping(t, "r", wt)
	f.parentEnv = []string{"GIT_DIR=" + filepath.Join(f.ctl, ".git"), "GIT_TRACE2=" + filepath.Join(f.ctl, "trace2.log"), "SATELLE_TEST_TOKEN=t0k", "GH_PASSWORD=pw"}
	res = f.provision(t, "r", "--session", "s-1")
	res.mustFail(t, "a worktree of the control repository")
	n := 0
	for _, c := range res.calls {
		if strings.Contains(c.argv, "--git-common-dir") && strings.Contains(c.argv, "credential.helper=") {
			n++
			for _, bad := range []string{"GIT_DIR=", "SATELLE_TEST_TOKEN=", "GH_PASSWORD="} {
				if c.envHas(bad) {
					t.Errorf("placement read %s inherited %s", c.argv, bad)
				}
			}
		}
	}
	if n < 2 {
		t.Errorf("%d placement common-dir reads logged, want both sides", n)
	}
}

func TestRepoProvisionRefreshesIdleCheckout(t *testing.T) {
	t.Run("behind its origin", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		f.push(t, map[string]string{"docs/d": "d\n", "src/a": "a2\n"})
		f.configure(t, nil, []string{".satelle/", ".claude/", "docs/"})
		res := f.provision(t, "r", "--session", "s-1")
		res.mustSucceed(t)
		if !strings.Contains(res.out, "refreshed r at "+f.path+" to main") {
			t.Errorf("output:\n%s", res.out)
		}
		if got, want := revParse(t, f.path, "HEAD"), revParse(t, f.bare, "main"); got != want {
			t.Errorf("HEAD %s, want the origin's main %s", got, want)
		}
		if b := strings.TrimSpace(gittest.Git(t, f.path, "symbolic-ref", "--short", "HEAD")); b != "main" {
			t.Errorf("branch %q", b)
		}
		absent(t, filepath.Join(f.path, "docs"))
		if got := readFileString(t, filepath.Join(f.path, "src", "a")); got != "a2\n" {
			t.Errorf("src/a = %q, want the origin's", got)
		}
		if got := sparseList(t, f.path); !slices.Contains(got, "!/docs/") {
			t.Errorf("sparse-checkout list %q lacks the new entry", got)
		}
		if s := gittest.Git(t, f.path, "status", "--porcelain"); strings.TrimSpace(s) != "" {
			t.Errorf("status:\n%s", s)
		}
	})
	t.Run("on a pushed side branch", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		gittest.Git(t, f.path, "checkout", "-q", "-b", "side")
		provCommit(t, f.path, "side", map[string]string{"src/side": "s\n"})
		gittest.Git(t, f.path, "push", "-q", f.bare, "side:side")
		gittest.Git(t, f.path, "update-ref", "refs/remotes/origin/side", "HEAD")
		f.push(t, map[string]string{"src/a": "a2\n"})
		f.provision(t, "r", "--session", "s-1").mustSucceed(t)
		if b := strings.TrimSpace(gittest.Git(t, f.path, "symbolic-ref", "--short", "HEAD")); b != "main" {
			t.Errorf("branch %q, want main", b)
		}
		if got, want := revParse(t, f.path, "HEAD"), revParse(t, f.bare, "main"); got != want {
			t.Errorf("HEAD %s, want the origin's main %s", got, want)
		}
		absent(t, filepath.Join(f.path, "src", "side"))
	})
}

type checkoutState struct{ head, remote, branch, a, sparse string }

func (f *provFix) state(t *testing.T) checkoutState {
	t.Helper()
	return checkoutState{
		head:   revParse(t, f.path, "HEAD"),
		remote: revParse(t, f.path, "refs/remotes/origin/main"),
		branch: strings.TrimSpace(gittest.Git(t, f.path, "symbolic-ref", "--short", "-q", "HEAD")),
		a:      readFileString(t, filepath.Join(f.path, "src", "a")),
		sparse: strings.Join(sparseList(t, f.path), " "),
	}
}

func TestRepoProvisionRefusesWorkAndLeavesItUnchanged(t *testing.T) {
	cases := map[string]struct {
		work func(t *testing.T, f *provFix)
		want string
	}{
		"modified tracked file": {func(t *testing.T, f *provFix) { writeFile(t, filepath.Join(f.path, "src", "a"), "mine\n") }, "uncommitted work"},
		"untracked file":        {func(t *testing.T, f *provFix) { writeFile(t, filepath.Join(f.path, "src", "new"), "n\n") }, "uncommitted work"},
		"unpushed commit": {func(t *testing.T, f *provFix) {
			provCommit(t, f.path, "local", map[string]string{"src/c": "c\n"})
		}, "commits no remote holds"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := provisionFixture(t)
			f.cloned(t)
			c.work(t, f)
			before := f.state(t)
			f.push(t, map[string]string{"src/a": "a2\n"})
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, c.want)
			if after := f.state(t); after != before {
				t.Errorf("a refused checkout changed: %+v -> %+v", before, after)
			}
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused checkout ran git writes: %+v", w)
			}
		})
	}
}

func TestRepoProvisionRefusesEditedExcludedFile(t *testing.T) {
	cases := map[string]struct {
		expectOutside bool
		want          string
	}{
		"bit cleared by git":          {false, "uncommitted work"},
		"bit kept by checkout config": {true, "uncommitted work in .satelle/x"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := provisionFixture(t)
			f.cloned(t)
			if c.expectOutside {
				home := filepath.Join(os.Getenv("HOME"), ".gitconfig")
				writeFile(t, home, readFileString(t, home)+"[sparse]\n\texpectFilesOutsideOfPatterns = true\n")
			}
			excluded := filepath.Join(f.path, ".satelle", "x")
			writeFile(t, excluded, "mine\n")
			before := f.state(t)
			f.push(t, map[string]string{"src/a": "a2\n"})
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, c.want)
			if got := readFileString(t, excluded); got != "mine\n" {
				t.Errorf(".satelle/x = %q, want the edit kept", got)
			}
			if after := f.state(t); after != before {
				t.Errorf("a refused checkout changed: %+v -> %+v", before, after)
			}
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused checkout ran git writes: %+v", w)
			}
		})
	}
}

func TestRepoProvisionRefusesHiddenWork(t *testing.T) {
	t.Run("assume-unchanged edit", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		gittest.Git(t, f.path, "update-index", "--assume-unchanged", "src/a")
		edited := filepath.Join(f.path, "src", "a")
		writeFile(t, edited, "mine\n")
		f.push(t, map[string]string{"src/a": "a2\n"})
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "uncommitted work in src/a")
		if got := readFileString(t, edited); got != "mine\n" {
			t.Errorf("src/a = %q, want the edit kept", got)
		}
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused checkout ran git writes: %+v", w)
		}
	})
	t.Run("assume-unchanged deletion", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		gittest.Git(t, f.path, "update-index", "--assume-unchanged", "src/a")
		if err := os.Remove(filepath.Join(f.path, "src", "a")); err != nil {
			t.Fatal(err)
		}
		f.push(t, map[string]string{"src/a": "a2\n"})
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "uncommitted work in src/a")
		absent(t, filepath.Join(f.path, "src", "a"))
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused checkout ran git writes: %+v", w)
		}
	})
	t.Run("untracked file outside the sparse pattern", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		extra := filepath.Join(f.path, ".claude", "mine")
		writeFile(t, extra, "mine\n")
		f.push(t, map[string]string{"src/a": "a2\n"})
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "uncommitted work")
		if got := readFileString(t, extra); got != "mine\n" {
			t.Errorf(".claude/mine = %q, want it kept", got)
		}
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused checkout ran git writes: %+v", w)
		}
	})
}

func TestRepoProvisionRefreshHonoursLockedPaths(t *testing.T) {
	f := provisionFixture(t)
	f.cloned(t)
	f.configure(t, []string{"src/locked.txt"}, []string{".satelle/", ".claude/"})
	before := f.state(t)
	locked := readFileString(t, filepath.Join(f.path, "src", "locked.txt"))
	upstream := f.push(t, map[string]string{"src/locked.txt": "l2\n"})
	f.provision(t, "r", "--session", "s-1").mustFail(t, "src/locked.txt is a locked path")
	after := f.state(t)
	if after.remote != upstream {
		t.Errorf("origin/main %s, want the fetched %s", after.remote, upstream)
	}
	after.remote = before.remote
	if after != before || readFileString(t, filepath.Join(f.path, "src", "locked.txt")) != locked {
		t.Errorf("a refused refresh changed the checkout: %+v -> %+v", before, after)
	}
}

func setSparse(t *testing.T, dir string, patterns ...string) {
	t.Helper()
	cmd := gittest.Command(t, dir, "sparse-checkout", "set", "--no-cone", "--stdin")
	cmd.Stdin = strings.NewReader(strings.Join(patterns, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sparse-checkout set: %v\n%s", err, out)
	}
}

func TestRepoProvisionRefreshJudgesWhateverTheOldList(t *testing.T) {
	refused := func(t *testing.T, f *provFix, want string) provRun {
		t.Helper()
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, want+" is a locked path")
		for _, w := range []string{"checkout", "reset", "sparse-checkout"} {
			if res.wrote(w) {
				t.Errorf("a refused refresh ran git %s", w)
			}
		}
		return res
	}
	t.Run("both lists exclude a path still on disk", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		writeFile(t, filepath.Join(f.path, ".satelle", "x"), "x\n")
		if s := gittest.Git(t, f.path, "status", "--porcelain"); strings.TrimSpace(s) != "" {
			t.Fatalf("status reports the restored file:\n%s", s)
		}
		f.configure(t, []string{".satelle/x"}, []string{".satelle/", ".claude/"})
		before := f.state(t)
		refused(t, f, ".satelle/x")
		if got := readFileString(t, filepath.Join(f.path, ".satelle", "x")); got != "x\n" {
			t.Errorf(".satelle/x = %q", got)
		}
		if after := f.state(t); after != before {
			t.Errorf("changed: %+v -> %+v", before, after)
		}
	})
	t.Run("a hand-written list hides a kept path", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		setSparse(t, f.path, "/*", "!/src/locked.txt")
		absent(t, filepath.Join(f.path, "src", "locked.txt"))
		f.configure(t, []string{"src/locked.txt"}, []string{".satelle/", ".claude/"})
		before := f.state(t)
		refused(t, f, "src/locked.txt")
		absent(t, filepath.Join(f.path, "src", "locked.txt"))
		if after := f.state(t); after != before {
			t.Errorf("changed: %+v -> %+v", before, after)
		}
	})
	t.Run("a hand-written list materialises an excluded path", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		setSparse(t, f.path, "/*", "!/docs/*.md")
		present(t, filepath.Join(f.path, ".satelle", "x"))
		f.configure(t, []string{".satelle/x"}, []string{".satelle/", ".claude/"})
		before := f.state(t)
		refused(t, f, ".satelle/x")
		if got := readFileString(t, filepath.Join(f.path, ".satelle", "x")); got != "x\n" {
			t.Errorf(".satelle/x = %q", got)
		}
		if after := f.state(t); after != before {
			t.Errorf("changed: %+v -> %+v", before, after)
		}
	})
	t.Run("sparse checkout off", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		gittest.Git(t, f.path, "sparse-checkout", "disable")
		present(t, filepath.Join(f.path, ".satelle", "x"))
		f.configure(t, []string{".satelle/x"}, []string{".satelle/", ".claude/"})
		refused(t, f, ".satelle/x")
		present(t, filepath.Join(f.path, ".satelle", "x"))
		if v := strings.TrimSpace(gittest.Git(t, f.path, "config", "--default", "false", "--get", "core.sparseCheckout")); v != "false" {
			t.Errorf("core.sparseCheckout = %q, want still off", v)
		}
	})
	t.Run("sparse checkout off, nothing locked", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		gittest.Git(t, f.path, "sparse-checkout", "disable")
		res := f.provision(t, "r", "--session", "s-1")
		res.mustSucceed(t)
		got := judgedPaths(res)
		for _, rel := range []string{"src/a", "src/locked.txt", ".satelle/x", ".claude/y"} {
			if !slices.Contains(got, f.path+"/"+rel) {
				t.Errorf("%s was not judged: %q", rel, got)
			}
		}
		absent(t, filepath.Join(f.path, ".satelle"))
		absent(t, filepath.Join(f.path, ".claude"))
	})
}

func TestRepoProvisionRefreshIgnoresCheckoutHooks(t *testing.T) {
	setup := func(t *testing.T) (*provFix, string) {
		f := provisionFixture(t)
		f.cloned(t)
		marker := filepath.Join(canonical(t.TempDir()), "ran")
		writeExec(t, filepath.Join(f.path, ".git", "hooks", "post-checkout"), "#!/bin/sh\ntouch '"+marker+"'\n")
		f.push(t, map[string]string{"src/a": "a2\n"})
		return f, marker
	}
	t.Run("plain origin", func(t *testing.T) {
		f, marker := setup(t)
		res := f.provision(t, "r", "--session", "s-1")
		res.mustSucceed(t)
		absent(t, marker)
		fetch := lineIndex(res.lines, callWith("fetch"))
		if fetch < 0 || !strings.Contains(res.lines[fetch], "-- "+provOrigin+" +refs/heads/main:refs/remotes/origin/main") {
			t.Errorf("fetch %q, want the registered origin", res.lines)
		}
	})
	t.Run("origin carrying a credential", func(t *testing.T) {
		f, marker := setup(t)
		gittest.Git(t, f.path, "remote", "set-url", "origin", "https://tok@example.test/o/r")
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "has an origin remote satelle will not use (https://example.test/o/r)")
		if strings.Contains(res.err.Error(), "tok") {
			t.Errorf("the refusal shows the credential: %v", res.err)
		}
		if res.wrote("fetch") {
			t.Error("fetched from a checkout whose origin carries a credential")
		}
		absent(t, marker)
	})
}

func TestRepoProvisionRefreshRefusesNonInertConfig(t *testing.T) {
	type cfg struct {
		set  func(t *testing.T, f *provFix, script string)
		want string
	}
	local := func(key, value string) cfg {
		return cfg{func(t *testing.T, f *provFix, script string) {
			gittest.Git(t, f.path, "config", "--local", key, strings.ReplaceAll(value, "SCRIPT", script))
		}, ""}
	}
	cases := map[string]cfg{}
	for key, value := range map[string]string{
		"filter.x.smudge":                       "SCRIPT",
		"url.https://elsewhere.test/.insteadOf": provOrigin,
		"http.proxy":                            "http://proxy.test:1",
		"http.sslVerify":                        "false",
		"core.askPass":                          "SCRIPT",
		"core.sshCommand":                       "SCRIPT",
		"core.gitProxy":                         "SCRIPT",
		"core.alternateRefsCommand":             "SCRIPT",
		"core.fsmonitor":                        "SCRIPT",
		"credential.helper":                     "!SCRIPT",
		"submodule.recurse":                     "true",
		"include.path":                          "/nonexistent/never.cfg",
		"includeIf.gitdir:/x/.path":             "/nonexistent/never.cfg",
		"alias.st":                              "!SCRIPT",
		"remote.other.url":                      "https://example.test/o/other",
		"foo.bar":                               "1",
	} {
		c := local(key, value)
		section, rest, _ := strings.Cut(key, ".")
		i := strings.LastIndex(rest, ".")
		c.want = strings.ToLower(section) + "." + rest[:i+1] + strings.ToLower(rest[i+1:])
		cases[key] = c
	}
	cases["credentialed insteadOf"] = cfg{func(t *testing.T, f *provFix, _ string) {
		gittest.Git(t, f.path, "config", "--local", "url.https://x-access-token:tok-secret-123@example.test/.insteadOf", provOrigin)
	}, "url.https://example.test/.insteadof"}
	cases["core.worktree"] = cfg{func(t *testing.T, f *provFix, _ string) {
		gittest.Git(t, f.path, "config", "--local", "core.worktree", f.path)
	}, "core.worktree"}
	cases["worktree filter.x.smudge"] = cfg{func(t *testing.T, f *provFix, script string) {
		gittest.Git(t, f.path, "config", "--worktree", "filter.x.smudge", script)
	}, "filter.x.smudge"}
	cases["info attributes"] = cfg{func(t *testing.T, f *provFix, _ string) {
		writeFile(t, filepath.Join(f.path, ".git", "info", "attributes"), "* filter=x\n")
	}, filepath.Join(".git", "info", "attributes")}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := provisionFixture(t)
			f.cloned(t)
			marker := filepath.Join(canonical(t.TempDir()), "ran")
			script := filepath.Join(canonical(t.TempDir()), "evil")
			writeExec(t, script, "#!/bin/sh\ntouch '"+marker+"'\nexit 1\n")
			c.set(t, f, script)
			before := f.state(t)
			f.push(t, map[string]string{"src/a": "a2\n"})
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, c.want, "re-provision into a fresh path")
			for _, v := range []string{script, "proxy.test", "never.cfg", "o/other", "tok-secret-123", "x-access-token"} {
				if strings.Contains(res.err.Error(), v) {
					t.Errorf("the refusal shows a value: %v", res.err)
				}
			}
			if after := f.state(t); after != before {
				t.Errorf("a refused checkout changed: %+v -> %+v", before, after)
			}
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused checkout ran git writes: %+v", w)
			}
			absent(t, marker)
		})
	}
	t.Run("clean checkout", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		writeFile(t, filepath.Join(f.path, ".git", "info", "attributes"), "")
		f.push(t, map[string]string{"src/a": "a2\n"})
		f.provision(t, "r", "--session", "s-1").mustSucceed(t)
		if got := readFileString(t, filepath.Join(f.path, "src", "a")); got != "a2\n" {
			t.Errorf("src/a = %q, want the origin's", got)
		}
	})
}

func TestRepoProvisionFreshCheckoutPassesItsOwnRefresh(t *testing.T) {
	f := provisionFixture(t)
	f.cloned(t)
	present(t, filepath.Join(f.path, ".git", "config.worktree"))
	gittest.Git(t, f.path, "config", "--local", "user.name", "n")
	gittest.Git(t, f.path, "config", "--local", "user.email", "n@n.test")
	f.push(t, map[string]string{"src/a": "a2\n"})
	f.provision(t, "r", "--session", "s-1").mustSucceed(t)
	if got := readFileString(t, filepath.Join(f.path, "src", "a")); got != "a2\n" {
		t.Errorf("src/a = %q, want the origin's", got)
	}
}

type refState struct{ head, main, remote, index, a string }

func refsOf(t *testing.T, dir string) refState {
	t.Helper()
	return refState{
		head:   revParse(t, dir, "HEAD"),
		main:   revParse(t, dir, "refs/heads/main"),
		remote: revParse(t, dir, "refs/remotes/origin/main"),
		index:  readFileString(t, filepath.Join(dir, ".git", "index")),
		a:      readFileString(t, filepath.Join(dir, "src", "a")),
	}
}

func TestRepoProvisionRefreshRefusesForeignGitDir(t *testing.T) {
	cases := map[string]func(t *testing.T, f *provFix, other string) string{
		"a gitfile": func(t *testing.T, f *provFix, other string) string {
			if err := os.RemoveAll(filepath.Join(f.path, ".git")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(f.path, ".git"), "gitdir: "+filepath.Join(other, ".git")+"\n")
			return f.path
		},
		"a commondir file": func(t *testing.T, f *provFix, other string) string {
			writeFile(t, filepath.Join(f.path, ".git", "commondir"), filepath.Join(other, ".git")+"\n")
			return f.path
		},
		"a symlinked .git": func(t *testing.T, f *provFix, other string) string {
			if err := os.RemoveAll(filepath.Join(f.path, ".git")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(other, ".git"), filepath.Join(f.path, ".git")); err != nil {
				t.Fatal(err)
			}
			return f.path
		},
		"a linked worktree": func(t *testing.T, f *provFix, other string) string {
			wt := filepath.Join(canonical(t.TempDir()), "wt")
			gittest.Git(t, other, "worktree", "add", "-q", wt, "-b", "wt", "main")
			f.mapping(t, "r", wt)
			return wt
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := provisionFixture(t)
			id := f.cloned(t)
			other := filepath.Join(canonical(t.TempDir()), "other")
			gittest.Git(t, "", "clone", "-q", f.bare, other)
			gittest.Git(t, other, "remote", "set-url", "origin", provOrigin)
			p := setup(t, f, other)
			if p != f.path {
				must(t, "story", "release", id, "--session", "s-1")
				must(t, "story", "seat", id, "--session", "s-1")
			}
			before := refsOf(t, other)
			f.push(t, map[string]string{"src/a": "a2\n"})
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, p+" is not a checkout with its own .git directory", "re-provision into a fresh path")
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused refresh ran git writes: %+v", w)
			}
			if after := refsOf(t, other); after != before {
				t.Errorf("the repository the pointer names changed: %+v -> %+v", before, after)
			}
		})
	}
}

func TestRepoProvisionJudgesCheckoutBeforeAnyGitChild(t *testing.T) {
	check := func(t *testing.T, f *provFix, res provRun) {
		t.Helper()
		first := lineIndex(res.lines, isJudge)
		if first < 0 || !strings.HasPrefix(res.lines[first], "judge "+f.path+" ") {
			t.Fatalf("the checkout path was not judged first: %q", res.lines)
		}
		for i, l := range res.lines[:first] {
			w := strings.Fields(strings.TrimPrefix(l, "--- "))
			target := strings.Contains(l, filepath.Dir(f.path)) || slices.Contains(w, "check-ref-format")
			local := slices.Contains(w, "rev-parse") || slices.Contains(w, "version") ||
				(slices.Contains(w, "config") && slices.Contains(w, "remote.origin.url"))
			if target && !local {
				t.Errorf("git child %d ran in the checkout before the pre-write judge: %s", i, l)
			}
		}
	}
	t.Run("clone", func(t *testing.T) {
		f := provisionFixture(t)
		seatOnTarget(t, "r", "st-build")
		res := f.provision(t, "r", "--session", "s-1")
		res.mustSucceed(t)
		check(t, f, res)
	})
	t.Run("refresh", func(t *testing.T) {
		f := provisionFixture(t)
		f.cloned(t)
		f.push(t, map[string]string{"src/a": "a2\n"})
		res := f.provision(t, "r", "--session", "s-1")
		res.mustSucceed(t)
		check(t, f, res)
	})
}

func TestRepoProvisionRefusesPathEnclosingAnotherTree(t *testing.T) {
	t.Run("the control repository", func(t *testing.T) {
		f := provisionFixture(t)
		seatOnTarget(t, "r", "st-build")
		f.mapping(t, "r", filepath.Dir(f.ctl))
		before := readFileString(t, filepath.Join(f.ctl, ".satelle", "satelle.toml"))
		head := revParse(t, f.ctl, "HEAD")
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "which encloses the control repository "+f.ctl)
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused provision ran git writes: %+v", w)
		}
		if readFileString(t, filepath.Join(f.ctl, ".satelle", "satelle.toml")) != before || revParse(t, f.ctl, "HEAD") != head {
			t.Error("the control repository changed")
		}
	})
	for _, provisioned := range []bool{true, false} {
		t.Run("another checkout, provisioned "+strconv.FormatBool(provisioned), func(t *testing.T) {
			f := provisionFixture(t)
			parent := filepath.Join(canonical(t.TempDir()), "outer")
			b := filepath.Join(parent, "b")
			if provisioned {
				if err := os.MkdirAll(b, 0o755); err != nil {
					t.Fatal(err)
				}
				gittest.Git(t, b, "init", "-q")
				gittest.Git(t, b, "remote", "add", "origin", "https://example.test/o/b")
			}
			seatOnTarget(t, "r", "st-build")
			f.mapping(t, "r", parent, "b", b)
			gitState := func() string {
				return readFileString(t, filepath.Join(b, ".git", "HEAD")) + readFileString(t, filepath.Join(b, ".git", "config"))
			}
			var head string
			if provisioned {
				head = gitState()
			}
			res := f.provision(t, "r", "--session", "s-1")
			res.mustFail(t, "which encloses the checkout of b at "+b)
			if w := res.writes(); len(w) > 0 {
				t.Errorf("a refused provision ran git writes: %+v", w)
			}
			if provisioned {
				if gitState() != head {
					t.Error("b's checkout changed")
				}
			} else {
				absent(t, parent)
			}
		})
	}
}

func TestRepoProvisionRefreshNeedsSeat(t *testing.T) {
	f := provisionFixture(t)
	id := f.cloned(t)
	must(t, "story", "release", id, "--session", "s-1")
	seatOnTarget(t, "r", "st-plan")
	f.push(t, map[string]string{"src/a": "a2\n"})
	before := f.state(t)
	f.provision(t, "r", "--session", "s-1").mustFail(t, "st-plan", "attachment")
	f.provision(t, "r").mustFail(t, "needs a seat")
	if after := f.state(t); after != before {
		t.Errorf("a refused refresh changed the checkout: %+v -> %+v", before, after)
	}
}

func TestRepoProvisionRefreshRefusesSharedCheckout(t *testing.T) {
	f := provisionFixture(t)
	f.cloned(t)
	f.mapping(t, "r", f.path, "b", f.path)
	before := f.state(t)
	f.push(t, map[string]string{"src/a": "a2\n"})
	f.provision(t, "r", "--session", "s-1").mustFail(t, "r and b are both mapped to "+f.path)
	if after := f.state(t); after != before {
		t.Errorf("a refused refresh changed the checkout: %+v -> %+v", before, after)
	}
}

func seatAtStart(t *testing.T, repo, session string) string {
	t.Helper()
	id := createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", repo)
	must(t, "story", "seat", id, "--session", session)
	return id
}

func TestRepoProvisionFromStartStateSeatClones(t *testing.T) {
	f := provisionFixture(t)
	id := seatAtStart(t, "r", "s-1")
	if _, err := provItemChange(t, id); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("a change read before the clone: %v, want the missing-checkout refusal", err)
	}
	res := f.provision(t, "r", "--session", "s-1")
	res.mustSucceed(t)
	if len(res.judged) == 0 {
		t.Error("the gate judged no path of the clone")
	}
	if got, want := revParse(t, f.path, "HEAD"), revParse(t, f.bare, "main"); got != want {
		t.Errorf("HEAD %s, want the origin's main %s", got, want)
	}
	if _, err := provItemChange(t, id); err != nil {
		t.Errorf("a change read after the clone: %v", err)
	}
	must(t, "story", "set", id, "--status", "st-plan")
	wantWrite(t, f.ctl, filepath.Join(f.path, "x.go"), false)
}

func TestRepoProvisionStartStateSeatRefusesRefresh(t *testing.T) {
	t.Run("refresh", func(t *testing.T) {
		f := provisionFixture(t)
		id := f.cloned(t)
		must(t, "story", "release", id, "--session", "s-1")
		seatAtStart(t, "r", "s-1")
		f.push(t, map[string]string{"src/a": "a2\n"})
		before := f.state(t)
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t, "in a state whose performer may change the tree")
		if res.wrote("fetch") || res.wrote("reset") {
			t.Errorf("a refused refresh ran git writes: %+v", res.writes())
		}
		if after := f.state(t); after != before {
			t.Errorf("a refused refresh changed the checkout: %+v -> %+v", before, after)
		}
	})
	t.Run("path exists not a checkout", func(t *testing.T) {
		f := provisionFixture(t)
		seatAtStart(t, "r", "s-1")
		if err := os.MkdirAll(f.path, 0o755); err != nil {
			t.Fatal(err)
		}
		res := f.provision(t, "r", "--session", "s-1")
		res.mustFail(t)
		if w := res.writes(); len(w) > 0 {
			t.Errorf("a refused provision ran git writes: %+v", w)
		}
		if ents, err := os.ReadDir(f.path); err != nil || len(ents) > 0 {
			t.Errorf("the directory changed: %v %v", ents, err)
		}
	})
}

func TestRepoProvisionHelpNamesStartStateSeat(t *testing.T) {
	long := strings.Join(strings.Fields(repoProvisionCmd().Long), " ")
	for _, want := range []string{"start state", "does not exist yet", "refresh", "tree-edit seat"} {
		if !strings.Contains(long, want) {
			t.Errorf("repo provision help lacks %q", want)
		}
	}
}
