//go:build linux

package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorReportsUnsafeBranchPrefix(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	withOriginMain(t, dir)
	withBranchPrefixes(t, dir, `["feature/", "bad-"]`)

	rep, _, _ := doctorJSON(t)
	var prefix []doctorIssue
	for _, is := range rep.Issues {
		if is.Check == "config" {
			t.Errorf("an unsafe prefix failed the configuration: %+v", is)
		}
		if strings.Contains(is.Problem, "branch_prefixes") {
			prefix = append(prefix, is)
		}
	}
	if len(prefix) != 1 || prefix[0].Check != checkReposName || !strings.Contains(prefix[0].Problem, "branch_prefixes: bad- is") ||
		!strings.Contains(prefix[0].Problem, "not a safe ref fragment: it does not end in /") || !strings.Contains(prefix[0].Fix, "[repo] branch_prefixes") {
		t.Fatalf("branch prefix issues %+v, want one repos issue naming \"bad-\"", prefix)
	}

	id := createID(t, "story", "create", "--title", "t")
	wt := filepath.Join(canonical(t.TempDir()), "wt")
	if deny, why := hookGate(t, dir, "s-free", "Bash", "", "git worktree add -b bad-"+id+" "+wt+" origin/main"); !deny || !strings.Contains(why, "not a safe ref fragment") {
		t.Errorf("worktree add under the unsafe prefix: deny %v, %q", deny, why)
	}
	if deny, why := hookGate(t, dir, "s-free", "Bash", "", "git worktree add -b feature/"+id+" "+wt+" origin/main"); deny {
		t.Errorf("worktree add under the safe prefix: refused: %s", why)
	}
}
