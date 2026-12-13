package kernel

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRefusesBadSelect(t *testing.T) {
	const slot = "[review]\ntier_tag = \"risk\"\n[review.select.review]\nhigh = [\"r1\", \"r2\"]\n"
	const probeGate = "agent = \"r1\"\n[gates.probe]\nskill = \"probe\"\n"
	for _, c := range []struct {
		name, judges, settings, agents string
		want                           []string
	}{
		{"valid", `agent = "r1"`, slot, "", nil},
		{"member fallback in the set", `agent = "r3"`, slot, `r1 = "r2"`, nil},
		{"unknown agent", `agent = "r1"`, "[review]\ntier_tag = \"risk\"\n[review.select.review]\nhigh = [\"r1\", \"ghost\"]\n", "", []string{"[review.select.review] high", `agent "ghost" is not in the agents catalog`}},
		{"write-capable member", `agent = "r1"`, "[review]\ntier_tag = \"risk\"\n[review.select.review]\nhigh = [\"r1\", \"writer\"]\n", "", []string{`gate "review"`, "writer", "may not judge"}},
		{"panel and slot", `agent = "r1"`, slot + "[review.panels.review]\nhigh = [\"r3\"]\n", "", []string{`gate "review" is under both [review.panels.review] and [review.select.review]`}},
		{"member fallback outside the set", `agent = "r3"`, slot, `r1 = "r3"`, []string{`judge "r1" fallback "r3" is outside the eligible set of [review.select.review] high`}},
		{"no tier_tag", `agent = "r1"`, "[review.select.review]\nhigh = [\"r1\"]\n", "", []string{"[review] select is set but tier_tag is not"}},
		{"check gate", probeGate, "[review]\ntier_tag = \"risk\"\n[review.select.probe]\nhigh = [\"r1\"]\n", "", []string{"[review.select.probe]", "runs a check skill"}},
		{"no such gate", `agent = "r1"`, "[review]\ntier_tag = \"risk\"\n[review.select.nogate]\nhigh = [\"r1\"]\n", "", []string{`[review.select.nogate]: no workflow has a gate "nogate"`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := fallbackRoot(t, c.judges, c.settings, fallbackLines(c.agents), "")
			write(t, filepath.Join(root, "skills", "probe.md"), "---\ntype: check\n---\n```sh\ntrue\n```\n")
			var all []string
			for _, p := range Validate(root) {
				all = append(all, p.Error())
			}
			joined := strings.Join(all, "\n")
			if c.want == nil {
				if len(all) != 0 {
					t.Fatalf("validate: %s", joined)
				}
				return
			}
			found := false
			for _, line := range all {
				ok := true
				for _, w := range c.want {
					ok = ok && strings.Contains(line, w)
				}
				found = found || ok
			}
			if !found {
				t.Fatalf("no problem holds %q:\n%s", c.want, joined)
			}
		})
	}
}
