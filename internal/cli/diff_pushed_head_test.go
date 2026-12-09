package cli

import (
	"strings"
	"testing"
)

func TestDiffHelpNamesThePushedHead(t *testing.T) {
	newMachine(t)
	for _, args := range [][]string{{"story", "diff", "--help"}, {"help", "workflows"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"refs/remotes/origin/<branch>", "read from the pushed head", "pushed_head", "read from the local branch", "fetches nothing"} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s lacks %q", strings.Join(args, " "), want)
			}
		}
	}
}
