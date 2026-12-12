//go:build !windows

package kernel

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
)

func coveredKernel(t *testing.T) (dir string, k *Kernel) {
	t.Helper()
	dir = t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "README"), "r\n")
	root := filepath.Join(dir, ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"line\"\n")
	write(t, filepath.Join(root, "agents.toml"), "[agents.r1]\ncommand = \"claude\"\ntools = [\"Read\"]\n")
	write(t, filepath.Join(root, "skills", "review.md"), "Review.\n")
	write(t, filepath.Join(root, "workflows", "line.toml"), `
[states.w]
start = true
[states.r]
[states.d]
terminal = true
[states.x]
terminal = true
[gates.code-ac]
skill = "review"
agent = "r1"
[gates.final]
skill = "review"
agent = "r1"
[[transition]]
from = ["w"]
to = "r"
groups = [{ gates = ["code-ac"] }]
[[transition]]
from = ["r"]
to = "w"
[[transition]]
from = ["w", "r"]
to = "d"
[[transition]]
from = ["r"]
to = "x"
groups = [{ gates = ["final"] }]
`)
	write(t, filepath.Join(dir, ".gitignore"), ".satelle/runtime/\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "config")
	pinTestOrigin(t, dir, outsideRuntime(t, root))
	gittest.Git(t, dir, "checkout", "-q", "-b", "feat/x")
	var err error
	k, err = Open(Options{Root: root, Runtime: outsideRuntime(t, root), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	registeredPin(k, outsideRuntime(t, root))
	k.Dispatcher = &fakeDispatcher{answers: map[string]string{"r1": accept}}
	return dir, k
}

func seated(t *testing.T, k *Kernel, dir string) item.Item {
	t.Helper()
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("t")}, "ada")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Seat(it.ID, "s1", "local:"+dir, "", "ada"); err != nil {
		t.Fatal(err)
	}
	return it
}

func moveTo(t *testing.T, k *Kernel, id, to string) TransitionResult {
	t.Helper()
	res, err := k.Transition(context.Background(), id, to, "ada")
	if err != nil {
		t.Fatalf("%s -> %s: %v", id, to, err)
	}
	if !res.Moved {
		t.Fatalf("%s -> %s did not move: %+v", id, to, res.Gates)
	}
	return res
}

func judgedItem(t *testing.T) (string, *Kernel, item.Item) {
	dir, k := coveredKernel(t)
	it := seated(t, k, dir)
	commitFile(t, dir, "story.go", "package story\n")
	res := moveTo(t, k, it.ID, "r")
	if c := res.Gates[0].Change; res.Gates[0].Result != gate.Accept || c == nil || c.Branch != "feat/x" || c.Hash == "" {
		t.Fatalf("code-ac result = %+v", res.Gates[0])
	}
	return dir, k, it
}

func frozenOf(t *testing.T, k *Kernel, id, to string) *item.Span {
	t.Helper()
	_, events, err := k.load(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(events) - 1; i >= 0; i-- {
		var m item.Move
		if events[i].Kind == item.KindTransitioned && events[i].Decode(&m) == nil && m.To == to {
			return m.Change
		}
	}
	t.Fatalf("no move to %s", to)
	return nil
}

func TestTheKernelDoesNotRefuseAnUnjudgedTerminalMove(t *testing.T) {
	dir, k, it := judgedItem(t)
	commitFile(t, dir, "later.go", "package later\n")
	res, err := k.Transition(context.Background(), it.ID, "d", "ada")
	if err != nil || !res.Moved {
		t.Fatalf("move to d after a later commit: moved %v, err %v", res.Moved, err)
	}
	head := gittest.Git(t, dir, "rev-parse", "HEAD")
	if fs := frozenOf(t, k, it.ID, "d"); fs == nil || fs.Head != head {
		t.Fatalf("frozen change = %+v, want head %s", fs, head)
	}
}

func TestNoKernelDeclarationDecidesAJudgedChange(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	banned := map[string]bool{"UncoveredError": true, "latestJudged": true, "uncovered": true}
	files := 0
	for _, p := range pkgs {
		for name, f := range p.Files {
			files++
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if banned[d.Name.Name] {
						t.Errorf("%s declares func %s", name, d.Name.Name)
					}
				case *ast.GenDecl:
					for _, s := range d.Specs {
						if ts, ok := s.(*ast.TypeSpec); ok && banned[ts.Name.Name] {
							t.Errorf("%s declares type %s", name, ts.Name.Name)
						}
					}
				}
			}
		}
	}
	if files == 0 {
		t.Fatal("parsed no kernel source file")
	}
}

func TestJudgedChangesReportNow(t *testing.T) {
	dir, k, it := judgedItem(t)
	one := func() JudgedChange {
		t.Helper()
		js, err := k.JudgedChanges(it.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(js) != 1 || js[0].Gate != "code-ac" || js[0].Transition != "w->r" || js[0].Result != gate.Accept || js[0].Branch != "feat/x" || js[0].Judged == "" {
			t.Fatalf("judged = %+v, want one code-ac accept on w->r", js)
		}
		return js[0]
	}
	if j := one(); j.Now != j.Judged || j.NowHead != gittest.Git(t, dir, "rev-parse", "HEAD") {
		t.Fatalf("before a later commit: %+v, want now == judged at HEAD", j)
	}
	commitFile(t, dir, "later.go", "package later\n")
	if j := one(); j.Now == j.Judged {
		t.Fatalf("after a later commit: %+v, want now != judged", j)
	}
	moveTo(t, k, it.ID, "d")
	if js, err := k.JudgedChanges(it.ID); err != nil || js == nil || len(js) != 0 {
		t.Fatalf("terminal item: judged = %#v, err %v, want an empty slice", js, err)
	}
}

func TestATerminalJudgeCoversTheChangeItSaw(t *testing.T) {
	dir, k, it := judgedItem(t)
	commitFile(t, dir, "later.go", "package later\n")
	res := moveTo(t, k, it.ID, "x")
	if res.Gates[0].Gate != "final" || res.Gates[0].Result != gate.Accept {
		t.Fatalf("final = %+v", res.Gates[0])
	}
	if fs := frozenOf(t, k, it.ID, "x"); fs == nil {
		t.Fatal("the move to x froze no change")
	}
}

func TestATerminalMoveWithoutAJudgedChangeMoves(t *testing.T) {
	dir, k := coveredKernel(t)
	legacy := seated(t, k, dir)
	if _, err := k.append(legacy.ID, gate.KindRun, "ada", gate.Result{Transition: "w->r", Gate: "code-ac", Result: gate.Accept, Coverage: "old"}); err != nil {
		t.Fatal(err)
	}
	none := seated(t, k, dir)
	commitFile(t, dir, "later.go", "package later\n")
	moveTo(t, k, legacy.ID, "d")
	moveTo(t, k, none.ID, "d")
}

func TestALegacyTerminalItemHasNoFrozenDiff(t *testing.T) {
	dir, k := coveredKernel(t)
	it := seated(t, k, dir)
	if _, err := k.append(it.ID, item.KindTransitioned, "ada", item.Move{From: "w", To: "d"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.ItemChange(it.ID); err == nil || !strings.Contains(err.Error(), "no frozen diff") {
		t.Fatalf("legacy terminal diff err = %v", err)
	}
}

func TestJudgedChangesSurviveALanding(t *testing.T) {
	for _, landing := range []string{"--ff-only", "--no-ff"} {
		t.Run(landing, func(t *testing.T) {
			dir, k := coveredKernel(t)
			gittest.Git(t, dir, "config", "diff.mnemonicPrefix", "true")
			gittest.Git(t, dir, "config", "diff.algorithm", "histogram")
			it := seated(t, k, dir)
			commitFile(t, dir, "story.go", "package story\n")
			moveTo(t, k, it.ID, "r")
			gittest.Git(t, dir, "checkout", "-q", "main")
			gittest.Git(t, dir, "merge", "-q", landing, "--no-edit", "feat/x")
			commitFile(t, dir, "bump.txt", "the release bump\n")
			js, err := k.JudgedChanges(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(js) != 1 || js[0].Now != js[0].Judged {
				t.Fatalf("after a %s landing and a bump: judged = %+v, want now == judged", landing, js)
			}
		})
	}
}

func TestALegacyHashAtItsBranchHeadIsAMismatch(t *testing.T) {
	dir, k, it := judgedItem(t)
	js, err := k.JudgedChanges(it.ID)
	if err != nil || len(js) != 1 {
		t.Fatalf("judged = %+v, %v", js, err)
	}
	head := gittest.Git(t, dir, "rev-parse", "HEAD")
	legacy := gate.Result{Transition: "w->r", Gate: "code-ac", Result: gate.Accept,
		Change: &gate.Change{Base: js[0].Base, Head: head, Branch: "feat/x", Hash: "legacy"}}
	if _, err := k.append(it.ID, gate.KindRun, "ada", legacy); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "checkout", "-q", "main")
	js, err = k.JudgedChanges(it.ID)
	if err != nil || len(js) != 2 {
		t.Fatalf("judged = %+v, %v", js, err)
	}
	j := js[1]
	if j.NowHead != head {
		t.Fatalf("now head %q, want the recorded head %q", j.NowHead, head)
	}
	if j.Judged != "legacy" || j.Now == j.Judged {
		t.Fatalf("a legacy hash at its recorded head: %+v, want a mismatch", j)
	}
	if j.Now != js[0].Now {
		t.Fatalf("now %q, want the pinned diff text's hash %q", j.Now, js[0].Now)
	}
}

func onlyJudged(t *testing.T, k *Kernel, id string) JudgedChange {
	t.Helper()
	js, err := k.JudgedChanges(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(js) != 1 {
		t.Fatalf("judged = %+v, want one entry", js)
	}
	return js[0]
}

func TestJudgedChangesReadThePushedHeadWhenTheBranchIsBehind(t *testing.T) {
	for _, onBranch := range []bool{false, true} {
		name := "release checkout on main"
		if onBranch {
			name = "checkout on the branch"
		}
		t.Run(name, func(t *testing.T) {
			dir, k, it := judgedItem(t)
			judged := gittest.Git(t, dir, "rev-parse", "HEAD")
			gittest.Git(t, dir, "update-ref", "refs/remotes/origin/feat/x", judged)
			if onBranch {
				gittest.Git(t, dir, "reset", "-q", "--hard", "HEAD~1")
			} else {
				gittest.Git(t, dir, "checkout", "-q", "main")
				gittest.Git(t, dir, "branch", "-f", "feat/x", "feat/x~1")
			}
			if j := onlyJudged(t, k, it.ID); j.NowHead != judged || j.Now != j.Judged || j.PushedHead != "" {
				t.Fatalf("behind its pushed head: %+v, want now == judged read at %s", j, judged)
			}
			moveTo(t, k, it.ID, "d")
			if fs := frozenOf(t, k, it.ID, "d"); fs == nil || fs.Head != judged {
				t.Fatalf("frozen change = %+v, want the pushed head %s", fs, judged)
			}
		})
	}
}

func TestJudgedChangesReadAPushedHeadPastTheJudgedOne(t *testing.T) {
	dir, k, it := judgedItem(t)
	commitFile(t, dir, "later.go", "package later\n")
	pushed := gittest.Git(t, dir, "rev-parse", "HEAD")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/feat/x", pushed)
	gittest.Git(t, dir, "reset", "-q", "--hard", "HEAD~1")
	if j := onlyJudged(t, k, it.ID); j.NowHead != pushed || j.Now == j.Judged || j.PushedHead != "" {
		t.Fatalf("pushed head past the judged one: %+v, want now read at %s and != judged", j, pushed)
	}
}

func TestJudgedChangesNameThePushedHeadWhenTheBranchIsAhead(t *testing.T) {
	t.Run("ahead", func(t *testing.T) {
		dir, k, it := judgedItem(t)
		judged := gittest.Git(t, dir, "rev-parse", "HEAD")
		gittest.Git(t, dir, "update-ref", "refs/remotes/origin/feat/x", judged)
		commitFile(t, dir, "later.go", "package later\n")
		head := gittest.Git(t, dir, "rev-parse", "HEAD")
		if j := onlyJudged(t, k, it.ID); j.NowHead != head || j.Now == j.Judged || j.PushedHead != judged {
			t.Fatalf("ahead of its pushed head: %+v, want now read at %s and pushed head %s", j, head, judged)
		}
	})
	t.Run("diverged", func(t *testing.T) {
		dir, k, it := judgedItem(t)
		head := gittest.Git(t, dir, "rev-parse", "HEAD")
		gittest.Git(t, dir, "checkout", "-q", "-b", "side", "HEAD~1")
		commitFile(t, dir, "side.go", "package side\n")
		sibling := gittest.Git(t, dir, "rev-parse", "HEAD")
		gittest.Git(t, dir, "checkout", "-q", "feat/x")
		gittest.Git(t, dir, "update-ref", "refs/remotes/origin/feat/x", sibling)
		if j := onlyJudged(t, k, it.ID); j.NowHead != head || j.Now != j.Judged || j.PushedHead != sibling {
			t.Fatalf("diverged from its pushed head: %+v, want now read locally at %s and pushed head %s", j, head, sibling)
		}
	})
	t.Run("equal", func(t *testing.T) {
		dir, k, it := judgedItem(t)
		head := gittest.Git(t, dir, "rev-parse", "HEAD")
		gittest.Git(t, dir, "update-ref", "refs/remotes/origin/feat/x", head)
		if j := onlyJudged(t, k, it.ID); j.NowHead != head || j.Now != j.Judged || j.PushedHead != "" {
			t.Fatalf("at its pushed head: %+v, want now == judged at %s and no pushed head", j, head)
		}
	})
}
