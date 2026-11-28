//go:build !windows

package kernel

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
)

func acKernel(t *testing.T, dir string) (*Kernel, *fakeDispatcher) {
	t.Helper()
	root := filepath.Join(dir, ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"line\"\n")
	write(t, filepath.Join(root, "agents.toml"), `
[agents.r1]
command = "claude"
tools = ["Read"]
`)
	write(t, filepath.Join(root, "skills", "review.md"), "Review.\n")
	write(t, filepath.Join(root, "workflows", "line.toml"), `
[states.a]
start = true
[states.b]
[states.c]
terminal = true
[gates.code-ac]
skill = "review"
agent = "r1"
[[transition]]
from = ["a"]
to = "b"
[[transition]]
from = ["b"]
to = "c"
groups = [{ gates = ["code-ac"] }]
`)
	k, err := Open(Options{Root: root, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	d := &fakeDispatcher{answers: map[string]string{"r1": accept}}
	k.Dispatcher = d
	return k, d
}

func mainRepo(t *testing.T) (dir string, k *Kernel, d *fakeDispatcher, m0 string) {
	t.Helper()
	dir = t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "README"), "r\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "init")
	k, d = acKernel(t, dir)
	write(t, filepath.Join(dir, ".gitignore"), ".satelle/runtime/\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "config")
	m0 = gittest.Git(t, dir, "rev-parse", "HEAD")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", m0)
	return dir, k, d, m0
}

func commitFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	write(t, filepath.Join(dir, name), body)
	gittest.Git(t, dir, "add", "--", name)
	gittest.Git(t, dir, "commit", "-q", "-m", "add "+name)
	return gittest.Git(t, dir, "rev-parse", "HEAD")
}

func seatedItem(t *testing.T, k *Kernel, dir, baseRef string) (item.Item, item.Seat) {
	t.Helper()
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("t")}, "ada")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Transition(context.Background(), it.ID, "b", "ada"); err != nil {
		t.Fatal(err)
	}
	s, err := k.Seat(it.ID, "s1", "local:"+dir, baseRef, "ada")
	if err != nil {
		t.Fatal(err)
	}
	return it, s
}

func advanceMain(t *testing.T, dir, branch string) string {
	t.Helper()
	gittest.Git(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "other/notes.md", "notes\n")
	m1 := commitFile(t, dir, "other/other.go", "package other\n")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", m1)
	gittest.Git(t, dir, "checkout", "-q", branch)
	gittest.Git(t, dir, "merge", "-q", "--no-edit", "origin/main")
	return m1
}

func TestTheJudgedBaseFollowsTheBaseBranchOnlyWhenBehindIt(t *testing.T) {
	cases := []struct {
		name  string
		run   func(t *testing.T, dir string, k *Kernel, m0 string) (item.Item, string)
		stale bool
	}{
		{"seated at the fork, main merged in: the merge base", func(t *testing.T, dir string, k *Kernel, m0 string) (item.Item, string) {
			gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
			it, _ := seatedItem(t, k, dir, "")
			commitFile(t, dir, "story.go", "package story\n")
			return it, advanceMain(t, dir, "feat/story")
		}, false},
		{"no origin/main: the recorded base", func(t *testing.T, dir string, k *Kernel, m0 string) (item.Item, string) {
			gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
			it, _ := seatedItem(t, k, dir, "")
			commitFile(t, dir, "story.go", "package story\n")
			advanceMain(t, dir, "feat/story")
			gittest.Git(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
			return it, m0
		}, false},
		{"re-seated on a story commit: the recorded base", func(t *testing.T, dir string, k *Kernel, m0 string) (item.Item, string) {
			gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
			s := commitFile(t, dir, "story.go", "package story\n")
			it, _ := seatedItem(t, k, dir, "")
			commitFile(t, dir, "more.go", "package story\n")
			return it, s
		}, false},
		{"HEAD inside the base branch: the recorded base", func(t *testing.T, dir string, k *Kernel, m0 string) (item.Item, string) {
			gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
			it, _ := seatedItem(t, k, dir, "")
			head := commitFile(t, dir, "story.go", "package story\n")
			gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", head)
			return it, m0
		}, false},
		{"stacked on a parent that advanced and was merged in: the parent's tip", func(t *testing.T, dir string, k *Kernel, m0 string) (item.Item, string) {
			gittest.Git(t, dir, "checkout", "-q", "-b", "chore/parent")
			commitFile(t, dir, "parent.go", "package parent\n")
			gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
			it, seat := seatedItem(t, k, dir, "chore/parent")
			if seat.BaseRef != "chore/parent" {
				t.Fatalf("seat base ref = %q", seat.BaseRef)
			}
			commitFile(t, dir, "story.go", "package story\n")
			gittest.Git(t, dir, "checkout", "-q", "chore/parent")
			p2 := commitFile(t, dir, "parent2.go", "package parent\n")
			gittest.Git(t, dir, "checkout", "-q", "feat/story")
			gittest.Git(t, dir, "merge", "-q", "--no-edit", "chore/parent")
			_, events, err := k.load(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if seats := item.FoldSeats(events); len(seats) != 1 || seats[0].BaseRef != "chore/parent" {
				t.Fatalf("folded seats = %+v", seats)
			}
			return it, p2
		}, false},
		{"rebased after seating: the recorded base, stale", func(t *testing.T, dir string, k *Kernel, m0 string) (item.Item, string) {
			gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
			s := commitFile(t, dir, "story.go", "package story\n")
			it, _ := seatedItem(t, k, dir, "")
			gittest.Git(t, dir, "reset", "-q", "--hard", "HEAD~1")
			commitFile(t, dir, "story.go", "package story // rebased\n")
			return it, s
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, k, _, m0 := mainRepo(t)
			it, want := c.run(t, dir, k, m0)
			d, stale, err := k.ItemChange(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			got := d.Base
			if got != want {
				t.Fatalf("judged base = %s, want %s (main fork %s)", got, want, m0)
			}
			if (stale != nil) != c.stale {
				t.Fatalf("stale = %v, want stale %v", stale, c.stale)
			}
		})
	}
}

func TestAMergeOfMainKeepsTheJudgedDiffToTheItemsOwnChange(t *testing.T) {
	dir, k, d, m0 := mainRepo(t)
	gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
	it, seat := seatedItem(t, k, dir, "")
	if seat.Base != m0 {
		t.Fatalf("seat base = %s, want the main fork %s", seat.Base, m0)
	}
	commitFile(t, dir, "story.go", "package story\n")
	m1 := advanceMain(t, dir, "feat/story")

	res, err := k.Transition(context.Background(), it.ID, "c", "ada")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Moved || len(res.Gates) != 1 || res.Gates[0].Gate != "code-ac" || res.Gates[0].Result != "accept" {
		t.Fatalf("transition = %+v", res)
	}
	if got := strings.Join(res.Gates[0].Changed, ","); got != "story.go" {
		t.Fatalf("judged paths = %q, want only the item's own story.go", got)
	}
	if len(d.reqs) == 0 {
		t.Fatal("code-ac was not dispatched")
	}
	prompt := d.reqs[len(d.reqs)-1].Prompt
	if !strings.Contains(prompt, "Base commit: "+m1) || !strings.Contains(prompt, "story.go") {
		t.Fatalf("the code-ac payload is not judged from main's tip %s over story.go:\n%s", m1, prompt)
	}
	for _, p := range []string{"other/notes.md", "other/other.go"} {
		if strings.Contains(prompt, p) {
			t.Fatalf("the code-ac payload carries merged-in main's %s:\n%s", p, prompt)
		}
	}
	if d, stale, err := k.ItemChange(it.ID); err != nil || stale != nil || d.Base != m1 {
		t.Fatalf("item base = %s, %v, %v; want %s", d.Base, stale, err, m1)
	}
}

func TestAReSeatKeepsTheItemsBase(t *testing.T) {
	cases := []struct {
		name    string
		baseRef string
		reseat  string
		release bool
		merge   bool
		want    func(dir, m0, story string) (seat, judged, ref string)
	}{
		{"parked and re-seated", "", "", true, false, func(dir, m0, story string) (string, string, string) { return m0, m0, "" }},
		{"re-seated in the same session", "", "", false, false, func(dir, m0, story string) (string, string, string) { return m0, m0, "" }},
		{"stacked on a parent", "chore/parent", "", false, false, func(dir, m0, story string) (string, string, string) {
			p := gittest.Git(t, dir, "rev-parse", "chore/parent")
			return p, p, "chore/parent"
		}},
		{"re-seated after a merge of main", "", "", false, true, func(dir, m0, story string) (string, string, string) {
			return m0, gittest.Git(t, dir, "rev-parse", "origin/main"), ""
		}},
		{"an explicit --base is taken as given", "", "HEAD", false, false, func(dir, m0, story string) (string, string, string) { return story, story, "HEAD" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, k, _, m0 := mainRepo(t)
			if c.baseRef != "" {
				gittest.Git(t, dir, "checkout", "-q", "-b", c.baseRef)
				commitFile(t, dir, "parent.go", "package parent\n")
			}
			gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
			it, _ := seatedItem(t, k, dir, c.baseRef)
			story := commitFile(t, dir, "story.go", "package story\n")
			if c.merge {
				advanceMain(t, dir, "feat/story")
			}
			session := "s1"
			if c.release {
				if err := k.Release(it.ID, "s1", "ada"); err != nil {
					t.Fatal(err)
				}
				session = "s2"
			}
			seat, err := k.Seat(it.ID, session, "local:"+dir, c.reseat, "ada")
			if err != nil {
				t.Fatal(err)
			}
			wantSeat, wantJudged, wantRef := c.want(dir, m0, story)
			if seat.Base != wantSeat || seat.BaseRef != wantRef {
				t.Fatalf("re-seat base = %s %q, want %s %q (story commit %s)", seat.Base, seat.BaseRef, wantSeat, wantRef, story)
			}
			d, stale, err := k.ItemChange(it.ID)
			if err != nil || stale != nil {
				t.Fatalf("item change: %v, stale %v", err, stale)
			}
			if d.Base != wantJudged {
				t.Fatalf("judged base = %s, want %s", d.Base, wantJudged)
			}
			wantPaths := "story.go"
			if c.reseat != "" {
				wantPaths = ""
			}
			if got := strings.Join(d.Paths, ","); got != wantPaths {
				t.Fatalf("paths = %q, want %q", got, wantPaths)
			}
		})
	}
}

func TestItemChangeListsUntrackedApart(t *testing.T) {
	dir, k, _, _ := mainRepo(t)
	gittest.Git(t, dir, "checkout", "-q", "-b", "feat/story")
	it, _ := seatedItem(t, k, dir, "")
	commitFile(t, dir, "story.go", "package story\n")
	write(t, filepath.Join(dir, "scratch.txt"), "s\n")
	d, _, err := k.ItemChange(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.Paths, ","); got != "story.go" {
		t.Fatalf("paths = %q, want the committed story.go only", got)
	}
	if got := strings.Join(d.Untracked, ","); got != "scratch.txt" {
		t.Fatalf("untracked = %q, want scratch.txt", got)
	}
}
