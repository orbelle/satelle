package item

import (
	"encoding/json"
	"strings"
)

type UnplainField struct {
	Field string
	Finds []string
}

func UnplainFields(body string) []UnplainField {
	var b struct {
		Question json.RawMessage   `json:"question"`
		Summary  json.RawMessage   `json:"summary"`
		Options  []json.RawMessage `json:"options"`
	}
	if json.Unmarshal([]byte(body), &b) != nil {
		return nil
	}
	var out []UnplainField
	add := func(field string, raw json.RawMessage) {
		var s string
		if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
			return
		}
		if finds := unplainFinds(s); len(finds) > 0 {
			out = append(out, UnplainField{Field: field, Finds: finds})
		}
	}
	add("question", b.Question)
	add("summary", b.Summary)
	for _, raw := range b.Options {
		var o struct {
			Label json.RawMessage `json:"label"`
			Cost  json.RawMessage `json:"cost"`
		}
		if json.Unmarshal(raw, &o) != nil {
			continue
		}
		ids := optionIDs([]json.RawMessage{raw})
		if len(ids) == 0 {
			continue
		}
		add("option "+ids[0]+" label", o.Label)
		add("option "+ids[0]+" cost", o.Cost)
	}
	return out
}

func unplainFinds(s string) []string {
	var finds []string
	if strings.Contains(s, "`") {
		finds = append(finds, "a backtick")
	}
	for _, tok := range strings.Fields(s) {
		tok = strings.Trim(tok, "()[]{}<>,;:'\"")
		tok = strings.TrimRight(tok, ".?!")
		tok = strings.Trim(tok, "()[]{}<>,;:'\"`")
		if looksLikePath(tok) {
			finds = append(finds, "a path ("+tok+")")
		}
	}
	for _, id := range IDShape.FindAllString(s, -1) {
		finds = append(finds, "an id ("+id+")")
	}
	return finds
}

func looksLikePath(tok string) bool {
	if !strings.Contains(tok, "/") {
		return false
	}
	if strings.Contains(tok, "://") || strings.Count(tok, "/") >= 2 || strings.HasSuffix(tok, "/") {
		return true
	}
	for _, p := range []string{"/", "./", "../", "~/", "."} {
		if strings.HasPrefix(tok, p) {
			return true
		}
	}
	last := tok[strings.LastIndex(tok, "/")+1:]
	if i := strings.LastIndex(last, "."); i >= 0 && i+1 < len(last) {
		c := last[i+1]
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	return false
}
