package gate

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/bobmcallan/satelle/internal/agent"
)

type Verdict struct {
	Verdict string `json:"verdict"`
	Notes   string `json:"notes"`
	Class   string `json:"class,omitempty"`
}

func ParseVerdict(text string) Verdict {
	v, _ := parseVerdict(text)
	return v
}

func keepVerdict(raw json.RawMessage) bool {
	var c Verdict
	return json.Unmarshal(raw, &c) == nil && (c.Verdict == Accept || c.Verdict == Reject)
}

func parseVerdict(text string) (Verdict, bool) {
	if raw, end, ok := agent.FencedObject(text, "notes", keepVerdict); ok {
		var fv Verdict
		_ = json.Unmarshal(raw, &fv)
		if later, ok := agent.LastObjectLenient(text[end:], "notes", keepVerdict); ok {
			var lv Verdict
			_ = json.Unmarshal(later, &lv)
			if lv.Verdict != fv.Verdict {
				return Verdict{Verdict: Reject, Notes: fmt.Sprintf("conflicting verdicts in the judge's answer: the last fenced json block says %q and a later verdict object says %q", fv.Verdict, lv.Verdict)}, false
			}
		}
		return fv, true
	}
	if raw, ok := agent.LastObjectLenient(text, "notes", keepVerdict); ok {
		var v Verdict
		_ = json.Unmarshal(raw, &v)
		return v, true
	}
	if m, ok := agent.MalformedObject(text, "verdict"); ok {
		excerpt := strings.TrimSpace(text[m.Start:min(len(text), m.Start+500)])
		return Verdict{Verdict: Reject, Notes: fmt.Sprintf(`malformed {"verdict":"accept"|"reject","notes":"..."} object in the judge's answer: %v at byte offset %d: %s`, m.Err, m.Offset, excerpt)}, false
	}
	snippet := strings.TrimSpace(text)
	if len(snippet) > 500 {
		snippet = snippet[len(snippet)-500:]
	}
	return Verdict{Verdict: Reject, Notes: `no {"verdict":"accept"|"reject","notes":"..."} object in the judge's answer: ` + snippet}, false
}

var legacyAnswerKey = regexp.MustCompile("\"decision\"\\s*:|`decision`")

func LegacyAnswerKey(text string) (string, bool) {
	if legacyAnswerKey.MatchString(text) {
		return "decision", true
	}
	return "", false
}
