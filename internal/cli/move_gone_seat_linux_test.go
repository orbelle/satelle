//go:build linux

package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/seatlife"
)

const goneSeatWorkflow = `name = "gw"
[states.open]
start = true
[states.approved]
[states.build]
performer = { agent = "agent-x9", skill = "chk" }
[states.done]
terminal = true
[gates.chk]
skill = "chk"
[[transition]]
from = ["open"]
to = "approved"
[[transition]]
from = ["open"]
to = "build"
[[transition]]
from = ["approved", "build"]
to = "done"
groups = [{ gates = ["chk"] }]
`

func goneSeatControl(t *testing.T) (ctl, tgt string) {
	t.Helper()
	targetHostGit(t)
	ctl = isolate(t)
	noTempRoots(t)
	must(t, "init")
	writeFile(t, filepath.Join(ctl, ".satelle", "agents.toml"), "[agents.agent-x9]\ncommand = \"session\"\n")
	writeFile(t, filepath.Join(ctl, ".satelle", "workflows", "gw.toml"), goneSeatWorkflow)
	writeFile(t, filepath.Join(ctl, ".satelle", "skills", "chk.md"), "---\ntype: check\n---\n```sh\nexit 0\n```\n")
	writeRepos(t, ctl, "web")
	tgt = checkoutWith(t, "https://github.com/o/web")
	writeFile(t, filepath.Join(tgt, "web", "a.go"), "package web\n")
	gittest.Git(t, tgt, "add", "-A")
	gittest.Git(t, tgt, "commit", "-q", "-m", "init")
	gittest.Git(t, tgt, "update-ref", "refs/remotes/origin/main", "HEAD")
	writeFile(t, filepath.Join(ctl, ".satelle", reporeg.LocalFile), "[repos.web]\npath = \""+tgt+"\"\n")
	must(t, "validate")
	return ctl, tgt
}

func goneSeatStory(t *testing.T, tgt, state string) (id, wt string) {
	t.Helper()
	id = createID(t, "story", "create", "--title", "t", "--workflow", "gw", "--repo", "web")
	must(t, "story", "set", id, "--status", state)
	wt = filepath.Join(canonical(t.TempDir()), "wt")
	gittest.Git(t, tgt, "worktree", "add", "-q", "-b", id, wt)
	goneSeat(t, id, "s-gone", "local:"+wt)
	return id, wt
}

func liveMover(t *testing.T, id string) {
	t.Helper()
	must(t, "story", "seat", id, "--session", "s-mover")
	if err := seatlife.Own(config.GlobalDir(), "s-mover", procgroup.Self()); err != nil {
		t.Fatal(err)
	}
}

func goneReleases(t *testing.T, id string) []item.SeatRelease {
	t.Helper()
	var out []item.SeatRelease
	for _, e := range chain(t, id) {
		var r item.SeatRelease
		if e.Kind == item.KindSeatReleased && e.Decode(&r) == nil && r.Session == "s-gone" {
			out = append(out, r)
		}
	}
	return out
}

func TestMoveReleasesAnchoredGoneSeatWhenStateEditsNoTree(t *testing.T) {
	_, tgt := goneSeatControl(t)
	id, _ := goneSeatStory(t, tgt, "approved")
	liveMover(t, id)
	out := must(t, "story", "set", id, "--status", "done", "--session", "s-mover")
	if !strings.Contains(out, "released the gone seat of session s-gone") {
		t.Fatalf("output lacks the gone-seat release:\n%s", out)
	}
	if st := storyStatus(t, id); st != "done" {
		t.Fatalf("status %q, want done\n%s", st, out)
	}
	lastGate, rel, moved := -1, -1, -1
	for i, e := range chain(t, id) {
		switch e.Kind {
		case gate.KindRun:
			lastGate = i
		case item.KindSeatReleased:
			if rel < 0 && strings.Contains(string(e.Payload), `"session":"s-gone"`) {
				if !strings.Contains(string(e.Payload), `"reason":"session-gone"`) {
					t.Fatalf("release payload %s", e.Payload)
				}
				rel = i
			}
		case item.KindTransitioned:
			moved = i
		}
	}
	if lastGate < 0 || moved <= lastGate || rel <= moved {
		t.Fatalf("gate %d, move %d, release %d: the release must follow the gate run and the recorded move", lastGate, moved, rel)
	}
}

func TestMoveKeepsGoneSeatWhenStateEditsTree(t *testing.T) {
	for _, state := range []string{"approved", "build"} {
		t.Run(state, func(t *testing.T) {
			_, tgt := goneSeatControl(t)
			id, _ := goneSeatStory(t, tgt, state)
			liveMover(t, id)
			out, err := run(t, "", "story", "set", id, "--status", "done", "--session", "s-mover")
			if state == "approved" {
				if err != nil || !strings.Contains(out, "released the gone seat of session s-gone") {
					t.Fatalf("control from approved: %v, want s-gone released\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "s-gone") || !strings.Contains(err.Error(), "s-mover") {
				t.Fatalf("move at a tree-editing state: %v, want the split refusal naming both seats\n%s", err, out)
			}
			if strings.Contains(out, "released the gone seat") {
				t.Fatalf("a tree-editing state released the gone seat:\n%s", out)
			}
			if got := seatSessions(t, id); !slices.Contains(got, "s-gone") {
				t.Fatalf("seats %v, want s-gone kept\n%s", got, out)
			}
			if rs := goneReleases(t, id); len(rs) != 0 {
				t.Fatalf("released %+v", rs)
			}
		})
	}
}

func TestGoneOnlySeatRefusesUntilReseated(t *testing.T) {
	t.Run("with a live anchor", func(t *testing.T) {
		_, tgt := goneSeatControl(t)
		id, wt := goneSeatStory(t, tgt, "approved")
		liveMover(t, id)
		gittest.Git(t, tgt, "worktree", "remove", "--force", wt)
		out := must(t, "story", "set", id, "--status", "done", "--session", "s-mover")
		rs := goneReleases(t, id)
		if st := storyStatus(t, id); st != "done" || len(rs) != 1 || rs[0].Reason != item.ReleaseSessionGone {
			t.Fatalf("status %q, releases %+v, want done with s-gone released session-gone\n%s", st, rs, out)
		}
	})
	t.Run("only seat", func(t *testing.T) {
		_, tgt := goneSeatControl(t)
		id, wt := goneSeatStory(t, tgt, "approved")
		gittest.Git(t, tgt, "worktree", "remove", "--force", wt)
		out, err := run(t, "", "story", "set", id, "--status", "done", "--session", "s-mover")
		if err == nil || !strings.Contains(err.Error(), "checkout moved") {
			t.Fatalf("move with the only seat's worktree removed: %v\n%s", err, out)
		}
		if got := seatSessions(t, id); !slices.Contains(got, "s-gone") {
			t.Fatalf("seats %v, want s-gone kept", got)
		}
		if rs := goneReleases(t, id); len(rs) != 0 {
			t.Fatalf("released %+v", rs)
		}
		must(t, "story", "seat", id, "--session", "s-mover")
		rs := goneReleases(t, id)
		if len(rs) != 1 || rs[0].Reason != "" {
			t.Fatalf("re-seat releases %+v, want one vacated release with no reason", rs)
		}
		out = must(t, "story", "set", id, "--status", "done", "--session", "s-mover")
		if st := storyStatus(t, id); st != "done" {
			t.Fatalf("status %q, want done\n%s", st, out)
		}
	})
}

func TestHelpTopicsDescribeGoneSeatReleaseOnMove(t *testing.T) {
	isolate(t)
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for topic, wants := range map[string][]string{
		"edit-gate": {
			"classes gone on this machine",
			"session-gone",
			"only by a gated move whose gates passed on the live anchoring seat's tree",
			"a move with no gates",
			"a rejected, held or refused move keep it",
			"just after the move is recorded and only while satelle still classes it gone",
			"only seat is kept",
			"may change the tree is kept",
		},
		"workflows": {
			"classes gone on this machine",
			"only by a gated move whose gates passed on the live anchoring seat's tree",
			"A move with no gates leaves the gone seat in place",
			"is kept",
		},
	} {
		got := flat(must(t, "help", topic))
		for _, w := range wants {
			if !strings.Contains(got, w) {
				t.Errorf("help %s lacks %q", topic, w)
			}
		}
	}
}
