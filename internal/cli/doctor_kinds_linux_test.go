//go:build linux

package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestDoctorPlainOutputUnchangedByKindAndRepos(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{"excluded path", func(t *testing.T) string {
			co := excludedPathFixture(t)
			return "repos: satelle: checkout " + co + " holds .satelle/, which .satelle/satelle.toml [repo] provision_exclude leaves out of a target checkout\n" +
				"  fix: satelle repo provision satelle --session <session> (on an idle checkout it re-applies the sparse pattern that leaves .satelle/ out)\n"
		}},
		{"unregistered part", func(t *testing.T) string {
			unregisteredPartFixture(t)
			return "repos: repos/x: not loaded: repos.toml registers no valid repository of that name\n" +
				"  fix: register it with satelle repo add x --origin <url> --path <dir>, or remove .satelle/repos/x/\n"
		}},
		{"onboarded twice", func(t *testing.T) string {
			a, b, co := twiceOnboardedFixture(t)
			return "repos: " + co + " is onboarded by two control repositories: " + a + " (as r) and " + b + " (as shared)\n" +
				"  fix: a checkout is onboarded by one control repository: remove its entry from one .satelle/repos.local.toml\n"
		}},
		{"non-repos", func(t *testing.T) string {
			f := newDoctorFixture(t)
			writeCheck(t, f, "printf 'first problem\\n'\nexit 1")
			return "check:fixture-check: first problem\n  fix: fix what it names\n"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := tc.setup(t)
			text, _ := run(t, "", "doctor")
			if n := strings.Count(text, block); n != 1 {
				t.Fatalf("plain output holds the fixed block %d times, want 1:\n%s\n--- want block ---\n%s", n, text, block)
			}
			if strings.Contains(text, `"kind"`) || strings.Contains(text, `"repos":`) || strings.Contains(text, "check-skill-") {
				t.Errorf("plain output carries a JSON field or kind:\n%s", text)
			}
			for _, l := range strings.Split(text, "\n") {
				if rest, ok := strings.CutPrefix(l, "repos: "); ok && strings.Contains(rest, "repos-") {
					t.Errorf("plain output carries a repos kind: %q", l)
				}
			}
			out, _ := run(t, "", "doctor", "--json")
			var rep doctorReport
			if err := json.Unmarshal([]byte(out), &rep); err != nil {
				t.Fatalf("doctor --json: %v\n%s", err, out)
			}
			lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
			tail := lines[len(lines)-1]
			if strings.HasPrefix(tail, "satelle doctor --resolve acts on ") {
				tail = lines[len(lines)-2]
			}
			if want := fmt.Sprintf("%d issue(s)", len(rep.Issues)); tail != want {
				t.Errorf("count line %q, want %q:\n%s", tail, want, text)
			}
		})
	}
}

func TestDoctorJSONNonReposIssuesHaveKindAndEmptyRepos(t *testing.T) {
	f := newDoctorFixture(t)
	writeCheck(t, f, "printf 'first problem\\n'\nexit 1")
	seen, finding := 0, false
	for _, is := range doctorRawIssues(t) {
		if is["check"] == "check:fixture-check" {
			finding = true
			if is["kind"] != kindCheckSkillFinding {
				t.Errorf("check issue kind %v, want %s", is["kind"], kindCheckSkillFinding)
			}
		}
		if is["check"] == checkReposName {
			continue
		}
		seen++
		if k, ok := is["kind"].(string); !ok || !kindPattern.MatchString(k) {
			t.Errorf("issue %v: kind %#v is not a lower-case identifier", is, is["kind"])
		}
		repos, ok := is["repos"].([]any)
		if !ok || len(repos) != 0 {
			t.Errorf("issue %v: repos %#v, want an empty list", is, is["repos"])
		}
	}
	if !finding || seen == 0 {
		t.Errorf("no non-repos issue seen (check finding %v)", finding)
	}
}
