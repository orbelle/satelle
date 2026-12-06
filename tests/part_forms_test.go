//go:build integration

package tests

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

var verdictDefaults = []string{"code-ac", "in_progress", "integration"}

func injectsEntry(entries []string, rel string, part bool) bool {
	if slices.Contains(entries, rel) {
		return true
	}
	if r, ok := strings.CutPrefix(rel, ".satelle/"); part && ok {
		return slices.Contains(entries, r)
	}
	return false
}

func standardInjectMissing(entries []string, part bool) bool {
	return !part && !slices.Contains(entries, workflowStandardSkill)
}

var injectLine = regexp.MustCompile(`(?m)^inject = \[[^\]]*\]`)

var quotedEntry = regexp.MustCompile(`"([^"]+)"`)

func rootedPartInject(conf string) string {
	return injectLine.ReplaceAllStringFunc(conf, func(line string) string {
		return quotedEntry.ReplaceAllStringFunc(line, func(q string) string {
			e := strings.Trim(q, `"`)
			if strings.HasPrefix(e, ".satelle/") || strings.HasPrefix(e, "/") {
				return q
			}
			return `".satelle/` + e + `"`
		})
	})
}

func verdictDefaultsMissing(guide, member string) []string {
	names := strings.Contains(guide, approveFromReviewSkill)
	var miss []string
	for _, w := range verdictDefaults {
		if strings.Contains(guide, w) || names && strings.Contains(member, w) {
			continue
		}
		miss = append(miss, w)
	}
	return miss
}

func TestPartFormsAreAccepted(t *testing.T) {
	partInject := []string{"principles/satelle-agent-goals.md", "principles/satelle-reference-not-restate.md"}
	if !injectsEntry(partInject, ".satelle/principles/satelle-agent-goals.md", true) {
		t.Error("a part's principles/satelle-agent-goals.md entry is not read as .satelle/principles/satelle-agent-goals.md")
	}
	if injectsEntry(partInject, ".satelle/principles/satelle-agent-goals.md", false) {
		t.Error("a repo's part-relative entry is read as its .satelle/ path")
	}
	if injectsEntry([]string{"principles/satelle-reference-not-restate.md"}, ".satelle/principles/satelle-agent-goals.md", true) {
		t.Error("a part without the entry is read as injecting it")
	}
	if standardInjectMissing(partInject, true) {
		t.Error("a part is asked to inject satelle-workflow-standard, which the factory root injects")
	}
	if !standardInjectMissing(partInject, false) {
		t.Error("a repo without the satelle-workflow-standard entry passes")
	}

	conf := "[hook]\ninject = [\"principles/satelle-agent-goals.md\", \".satelle/skills/x.md\"]\n"
	want := "[hook]\ninject = [\".satelle/principles/satelle-agent-goals.md\", \".satelle/skills/x.md\"]\n"
	if got := rootedPartInject(conf); got != want {
		t.Errorf("rootedPartInject = %q, want %q", got, want)
	}
	if got := rootedPartInject(want); got != want {
		t.Errorf("rootedPartInject rewrote rooted entries: %q", got)
	}

	member := "The defaults: verdict_gate=code-ac, verdict_from=in_progress, verdict_to=integration.\n"
	partGuide := "- **The review gate** names `" + approveFromReviewSkill + "` and goes on the route.\n"
	if miss := verdictDefaultsMissing(partGuide, member); len(miss) != 0 {
		t.Errorf("a guide naming %s, whose member says the defaults, misses %v", approveFromReviewSkill, miss)
	}
	if miss := verdictDefaultsMissing("The review gate is code-ac from in_progress to integration.\n", ""); len(miss) != 0 {
		t.Errorf("a guide saying the defaults misses %v", miss)
	}
	if miss := verdictDefaultsMissing("The review gate goes on the route.\n", member); !slices.Equal(miss, verdictDefaults) {
		t.Errorf("a guide that neither says nor names the defaults misses %v, want %v", miss, verdictDefaults)
	}
	if miss := verdictDefaultsMissing(partGuide, "nothing here\n"); !slices.Equal(miss, verdictDefaults) {
		t.Errorf("a guide naming a member that does not say the defaults misses %v, want %v", miss, verdictDefaults)
	}
}
