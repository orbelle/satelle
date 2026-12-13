//go:build !windows

package kernel

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/procgroup"
)

const ownGroupSleeperEnv = "SATELLE_TEST_OWNGROUP_SLEEPER"

func TestOwnGroupSleeperHelper(t *testing.T) {
	path := os.Getenv(ownGroupSleeperEnv)
	if path == "" {
		return
	}
	if err := syscall.Setpgid(0, 0); err != nil {
		os.Exit(2)
	}
	pgid, err := syscall.Getpgid(0)
	if err != nil {
		os.Exit(2)
	}
	if err := os.WriteFile(path+".tmp", fmt.Appendf(nil, "%d %d", os.Getpid(), pgid), 0o600); err != nil {
		os.Exit(2)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		os.Exit(2)
	}
	time.Sleep(60 * time.Second)
	os.Exit(0)
}

func sleeperLive(child int, marker string) int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		if l, _ := procgroup.ProbeIdentity(child); l == procgroup.Gone {
			return 0
		}
		return child
	}
	want := []byte("\x00" + ownGroupSleeperEnv + "=" + marker + "\x00")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if err == nil && bytes.Contains(append(append([]byte{0}, b...), 0), want) {
			return pid
		}
	}
	return 0
}

func readPids(path string, within time.Duration) ([]int, error) {
	deadline := time.Now().Add(within)
	for {
		if b, err := os.ReadFile(path); err == nil {
			var out []int
			for f := range strings.FieldsSeq(string(b)) {
				n, err := strconv.Atoi(f)
				if err != nil {
					return nil, fmt.Errorf("%s: %q", path, b)
				}
				out = append(out, n)
			}
			return out, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s not written within %v", path, within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestJudgePastGateTimeoutIsStoppedWithItsChildren(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	extra := "echo $$ > \"$d/judge\"\n" +
		ownGroupSleeperEnv + "=\"$d/child\" '" + exe + "' -test.run='^TestOwnGroupSleeperHelper$' &\n" +
		"while [ ! -s \"$d/child\" ]; do sleep 0.05; done\nwait\n"
	slow := newShim(t, "claude", `{"verdict":"accept","notes":"never"}`, extra)
	backup := newShim(t, "claude", `{"verdict":"accept","notes":"fallback"}`, "")

	repo := t.TempDir()
	root := filepath.Join(repo, ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"flow\"\n")
	write(t, filepath.Join(root, "agents.toml"), fmt.Sprintf("[agents.slow]\ncommand = %q\nfallback = \"backup\"\n[agents.backup]\ncommand = %q\n", slow.bin, backup.bin))
	write(t, filepath.Join(root, "skills", "review.md"), "Review.\n")
	write(t, filepath.Join(root, "workflows", "flow.toml"), `
[states.a]
start = true
[states.z]
terminal = true

[gates.review]
skill = "review"
agent = "slow"
timeout = "3s"

[[transition]]
from = ["a"]
to = "z"
groups = [{ gates = ["review"] }]
`)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Git = fakeGit{}
	k.Dispatcher = agent.Runner{}
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	res, err := k.Transition(context.Background(), it.ID, "z", "me")
	took := time.Since(start)
	if err != nil || res.Moved || gates(res) != "review=error" || took > 20*time.Second {
		t.Fatalf("transition: %v %s after %v", err, gates(res), took)
	}

	ids, err := readPids(filepath.Join(slow.dir, "child"), 5*time.Second)
	if err != nil || len(ids) != 2 {
		t.Fatalf("child pid: %v %v", ids, err)
	}
	child, pgid := ids[0], ids[1]
	judge, err := readPids(filepath.Join(slow.dir, "judge"), time.Second)
	if err != nil || len(judge) != 1 {
		t.Fatalf("judge pid: %v %v", judge, err)
	}
	if pgid != child || child == judge[0] {
		t.Fatalf("child %d in group %d, judge %d: want the child in its own group", child, pgid, judge[0])
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		live := sleeperLive(child, filepath.Join(slow.dir, "child"))
		if live == 0 {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(live, syscall.SIGKILL)
			t.Fatalf("the judge's child %d in its own process group outlived the gate time limit", live)
		}
		time.Sleep(20 * time.Millisecond)
	}

	recorded, _ := k.Cache.Events(it.ID, gate.KindRun)
	var r gate.Result
	if len(recorded) != 1 || recorded[0].Decode(&r) != nil {
		t.Fatalf("gate.run events: %d", len(recorded))
	}
	if r.Result != gate.Error || !strings.HasPrefix(r.Notes, "timed out after 3s (gates.review timeout)") {
		t.Fatalf("recorded %+v", r)
	}
	if backup.ran() {
		t.Fatal("a judge stopped at its time limit fell back")
	}
	if got, _ := k.Get(it.ID); got.Status != "a" {
		t.Fatalf("item moved to %q", got.Status)
	}
}
