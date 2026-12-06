package agent

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func keepVerdict(raw json.RawMessage) bool {
	var v struct {
		Verdict string `json:"verdict"`
	}
	return json.Unmarshal(raw, &v) == nil && (v.Verdict == "accept" || v.Verdict == "reject")
}

func keepAny(json.RawMessage) bool { return true }

func TestLastObjectLenient(t *testing.T) {
	for _, c := range []struct{ text, notes string }{
		{`{"verdict":"accept","notes":"a \. b"}`, `a \. b`},
		{`{"verdict":"accept","notes":"\d+"}`, `\d+`},
		{`{"verdict":"accept","notes":"C:\Users"}`, `C:\Users`},
		{`{"verdict":"accept","notes":"x \u12 y"}`, `x \u12 y`},
		{`{"verdict":"reject","notes":"\. and \n and \\"}`, "\\. and \n and \\"},
	} {
		if _, ok := LastObject(c.text, keepVerdict); ok {
			t.Errorf("strict LastObject read %s", c.text)
		}
		raw, ok := LastObjectLenient(c.text, "notes", keepVerdict)
		if !ok || !json.Valid(raw) {
			t.Errorf("lenient %s: %q %v", c.text, raw, ok)
			continue
		}
		var v struct{ Notes string }
		if err := json.Unmarshal(raw, &v); err != nil || v.Notes != c.notes {
			t.Errorf("lenient %s: notes %q, want %q (%v)", c.text, v.Notes, c.notes, err)
		}
	}

	for _, text := range []string{
		`{"verdict":"accept","notes":"x","class":"A\C1"}`,
		`{"verdict":"acc\ept","notes":"x"}`,
		`{"verd\ict":"accept","notes":"x"}`,
		`{"verdict":"accept","not\es":"a \. b"}`,
		`{"verdict":"accept","notes":"a \. b","class":"A\C1"}`,
		`{"verdict":"accept","notes":"unterminated \.`,
	} {
		offered := 0
		LastObjectLenient(text, "notes", func(json.RawMessage) bool { offered++; return true })
		if offered != 0 {
			t.Errorf("%s: offered %d candidates, want none", text, offered)
		}
	}

	for _, text := range []string{
		"thinking {\"verdict\":\"reject\",\"notes\":\"first\"} then {\"x\":1} and finally {\"verdict\":\"accept\",\"notes\":\"ok\"} done",
		"```json\n{\"verdict\": \"accept\", \"notes\": \"a\\n\\t\\\"b\\\\.c\\/\\u00e9\"}\n```",
		`{"x":{"verdict":"accept","notes":"ok"}}`,
		`{"verdict":"\u0061ccept","notes":"x"}`,
		"no json here",
		`{"verdict":"maybe"}`,
	} {
		for _, keep := range []func(json.RawMessage) bool{keepVerdict, keepAny} {
			sraw, sok := LastObject(text, keep)
			lraw, lok := LastObjectLenient(text, "notes", keep)
			if sok != lok || string(sraw) != string(lraw) {
				t.Errorf("%s: strict %q %v, lenient %q %v", text, sraw, sok, lraw, lok)
			}
		}
	}
}

func TestRepairMemberRootOnly(t *testing.T) {
	text := `{"x":{"notes":"a \. b"}}`
	if out, ok := repairMember(text, "notes"); ok {
		t.Fatalf("outer root repaired a nested notes: %q", out)
	}
	out, ok := repairMember(text[5:], "notes")
	if !ok || out != `{"notes":"a \\. b"}` {
		t.Fatalf("inner root: %q %v", out, ok)
	}
	raw, ok := LastObjectLenient(text, "notes", keepAny)
	if !ok || string(raw) != `{"notes":"a \\. b"}` {
		t.Fatalf("scan: %q %v", raw, ok)
	}
}

func fence(body string) string {
	return "Review done.\n\n```json\n" + body + "\n```\n"
}

func TestFencedObjectRepairsQuotesInLastNotesOnly(t *testing.T) {
	for _, c := range []struct{ notes, want string }{
		{`say "hi" and ["a"]`, `say "hi" and ["a"]`},
		{`map = { "k" = "v" }`, `map = { "k" = "v" }`},
		{`a "b" and \. c`, `a "b" and \. c`},
		{`ends "q" \`, `ends "q" \`},
		{`keeps \n and \" and "bare"`, "keeps \n and \" and \"bare\""},
	} {
		body := `{"verdict":"accept","notes":"` + c.notes + `"}`
		raw, _, ok := FencedObject(fence(body), "notes", keepVerdict)
		if !ok || !json.Valid(raw) {
			t.Errorf("%s: %q %v", body, raw, ok)
			continue
		}
		var v struct{ Verdict, Notes string }
		if err := json.Unmarshal(raw, &v); err != nil || v.Verdict != "accept" || v.Notes != c.want {
			t.Errorf("%s: %+v, want notes %q (%v)", body, v, c.want, err)
		}
		const head = `{"verdict":"accept","notes":"`
		if !strings.HasPrefix(string(raw), head) || !strings.HasSuffix(string(raw), `"}`) {
			t.Errorf("%s: bytes outside the notes span changed: %q", body, raw)
		}
	}
}

func TestFencedObjectRefusesAmbiguousNotes(t *testing.T) {
	for _, body := range []string{
		`{"notes":"say "hi" now","verdict":"accept"}`,
		`{"verdict":"accept","notes":"say "hi" now","class":"AC2"}`,
		`{"notes":"finding: say "hi", "verdict": "accept"}`,
		`{"verdict":"reject","notes":"finding: say "hi", "verdict": "accept"}`,
		`{"verdict":"accept","notes":"fine"}{"verdict":"reject"}`,
		`{"verdict":"accept","notes":"fine"}{"n":1,"verdict":"reject"}`,
		`{"verdict":"accept","notes":"a "b" c"}{"verdict":"reject"}`,
		`{"verdict":"accept","notes":"say "x": y"}`,
	} {
		offered := 0
		if raw, _, ok := FencedObject(fence(body), "notes", func(json.RawMessage) bool { offered++; return true }); ok || offered != 0 {
			t.Errorf("%s: offered %d, got %q %v, want no candidate", body, offered, raw, ok)
		}
	}
}

func TestFencedObjectNeverRepairsOtherMembers(t *testing.T) {
	for _, body := range []string{
		`{"verdict":acc,"notes":"a "b" c"}`,
		`{"verdict":"acc\ept","notes":"a "b""}`,
		`{"notes":"a "b" c","verdict":"acc\ept"}`,
		`{"verd"ict":"accept","notes":"x"}`,
		`{"verdict":"accept","notes":"x","class":"A\C1"}`,
		`{"verdict":"reject","notes":"pre \. ","verdict":"accept"}`,
		`{"verdict":"reject","notes":"pre \. ","class":"x"}`,
	} {
		offered := 0
		if raw, _, ok := FencedObject(fence(body), "notes", func(json.RawMessage) bool { offered++; return true }); ok || offered != 0 {
			t.Errorf("%s: offered %d, got %q %v, want no candidate", body, offered, raw, ok)
		}
	}
	if _, _, ok := FencedObject(fence(`{"verdict":"maybe","notes":"a "b""}`), "notes", keepVerdict); ok {
		t.Errorf("a repaired object whose verdict keep refuses was taken")
	}
}

func TestFencedObjectBlocks(t *testing.T) {
	text := "```json\n{\"verdict\":\"reject\",\"notes\":\"one\"}\n```\nprose\n~~~JSON\n{\"verdict\":\"accept\",\"notes\":\"two\"}\n~~~\nafter {\"verdict\":\"reject\"}\n```text\n{\"verdict\":\"reject\",\"notes\":\"three\"}\n```\n```json\n{\"verdict\":\"reject\",\"notes\":\"unclosed\"}\n"
	raw, end, ok := FencedObject(text, "notes", keepVerdict)
	if !ok || string(raw) != `{"verdict":"accept","notes":"two"}` {
		t.Fatalf("%q %v", raw, ok)
	}
	if !strings.HasPrefix(text[end:], "after ") {
		t.Fatalf("end %d is not just past the chosen block's closing fence: %q", end, text[end:])
	}
	if _, _, ok := FencedObject("```json\n{\"a\":1}\n```\n```go\nfunc f() {}\n```\n", "notes", keepVerdict); ok {
		t.Fatalf("a block without a verdict was taken")
	}
}

func TestMalformedObject(t *testing.T) {
	syntax := func(err error) bool {
		var se *json.SyntaxError
		return errors.As(err, &se)
	}
	eof := func(err error) bool { return errors.Is(err, io.ErrUnexpectedEOF) }
	two := `{"verdict":"acc\ept"} then {"verdict":"rej\ect"}`
	for _, c := range []struct {
		name, text    string
		start, offset int
		isErr         func(error) bool
	}{
		{"syntax", `pre {"verdict":"acc\ept"}`, 4, strings.Index(`pre {"verdict":"acc\ept"}`, `\ept`) + 1, syntax},
		{"eof", `{"verdict":"accept","notes":"unt`, 0, len(`{"verdict":"accept","notes":"unt`), eof},
		{"nested before key", `{"x":{"y":1},"verdict":"acc\ept"}`, 0, strings.Index(`{"x":{"y":1},"verdict":"acc\ept"}`, `\ept`) + 1, syntax},
		{"braces in string", `{"notes":"see { here } {","verdict":"acc\ept"}`, 0, strings.Index(`{"notes":"see { here } {","verdict":"acc\ept"}`, `\ept`) + 1, syntax},
		{"escaped quotes in string", `{"notes":"a {\"b\":1} c","verdict":"acc\ept"}`, 0, strings.Index(`{"notes":"a {\"b\":1} c","verdict":"acc\ept"}`, `\ept`) + 1, syntax},
		{"later wins", two, strings.LastIndex(two, "{"), strings.Index(two, `\ect`) + 1, syntax},
	} {
		m, ok := MalformedObject(c.text, "verdict")
		if !ok || m.Start != c.start || m.Offset != c.offset || !c.isErr(m.Err) {
			t.Errorf("%s: %+v %v, want start %d offset %d", c.name, m, ok, c.start, c.offset)
		}
	}
	for _, text := range []string{
		`{"notes":"a \"verdict\": x"}`,
		`{"verdict":"accept","notes":"x"}`,
		`{"verdict":"maybe"}`,
		`{"notes":"finding: say "hi", "verdict": "accept"}`,
		`no object here`,
	} {
		if m, ok := MalformedObject(text, "verdict"); ok {
			t.Errorf("%s: %+v, want none", text, m)
		}
	}
}
