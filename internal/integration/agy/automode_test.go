package agy

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func TestAgyFormatAutoMode(t *testing.T) {
	out, err := Hook{}.FormatAutoMode(common.AutoModeRules{Allow: []string{"command(a && b > c)"}, Lines: []string{"ignored"}})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("\\u0026")) || bytes.Contains(out, []byte("\\u003e")) || !bytes.Contains(out, []byte("command(a && b > c)")) {
		t.Errorf("output escaped or lost the rule:\n%s", out)
	}
	var top map[string]map[string][]string
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if len(top) != 1 || len(top["permissions"]) != 2 {
		t.Fatalf("keys = %v, want only permissions.allow and permissions.deny", top)
	}
	if !slices.Equal(top["permissions"]["allow"], []string{"command(a && b > c)"}) || top["permissions"]["deny"] == nil || len(top["permissions"]["deny"]) != 0 {
		t.Errorf("permissions = %#v", top["permissions"])
	}
	if !bytes.Contains(out, []byte(`"deny": []`)) {
		t.Errorf("empty deny not encoded as []:\n%s", out)
	}
}

func TestAgyParseAutoMode(t *testing.T) {
	r, err := Hook{}.ParseAutoMode([]byte(`{"allow":["command(go test *)","read_file(*)","command(go test *)"],"deny":["read_url(*)"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Allow, []string{"command(go test *)", "read_file(*)"}) || !slices.Equal(r.Deny, []string{"read_url(*)"}) || len(r.Lines) != 0 {
		t.Errorf("rules = %+v", r)
	}
	if r, err := (Hook{}).ParseAutoMode([]byte(`{}`)); err != nil || !r.Empty() {
		t.Errorf("empty object: %+v %v", r, err)
	}
	for body, want := range map[string]string{
		`{"allow":[],"hooks":{}}`:        "top-level hooks key",
		`{"allow":[],"ask":[]}`:          `unknown key "ask"`,
		`{"allow":["unsandboxed(*)"]}`:   "unsandboxed(...)",
		`{"allow":[1]}`:                  "allow is not an array of strings",
		`{"deny":null}`:                  "deny is null",
		`{"allow":"command(x)"}`:         "allow is not an array of strings",
		`{"allow":[]} {}`:                "data after its JSON object",
		`{"allow":[]`:                    "does not decode as a JSON object",
		`not json`:                       "does not decode as a JSON object",
		`null`:                           "does not decode as a JSON object",
		`[]`:                             "does not decode as a JSON object",
		`{"allow":["shell(x)"]}`:         `names action "shell"`,
		`{"allow":["command(x"]}`:        "<action>(<arguments>)",
		`{"allow":["command"]}`:          "<action>(<arguments>)",
		`{"allow":[" command(x)"]}`:      "whitespace",
		`{"allow":["command(x)\u0007"]}`: "control character",
		`{"deny":["command(a\nb)"]}`:     "control character",
	} {
		if _, err := (Hook{}).ParseAutoMode([]byte(body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseAutoMode(%s) = %v, want %q", body, err, want)
		}
	}
}

func decodeUseNumber(t *testing.T, b []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("decode: %v\n%s", err, b)
	}
	return m
}

func TestAgyMergeAutoMode(t *testing.T) {
	seed := []byte(`{"agentMode":"x","enableTerminalSandbox":true,"toolPermission":"ask","model":"m","trustedWorkspaces":["/w"],"big":12345678901234567890,"permissions":{"allow":["command(custom)"],"deny":["read_url(*)"],"ask":["mcp(*)"]}}`)
	rules := common.AutoModeRules{Allow: []string{"command(custom)", "command(a && b)"}, Deny: []string{"read_url(*)", "download_url(*)"}}
	m, err := Hook{}.MergeAutoMode(seed, rules)
	if err != nil || !m.Changed {
		t.Fatalf("merge: %+v %v", m, err)
	}
	if want := []string{"allow command(a && b)", "deny download_url(*)"}; !slices.Equal(m.Added, want) || m.Removed != nil {
		t.Errorf("added = %q removed = %q", m.Added, m.Removed)
	}
	if bytes.Contains(m.Body, []byte("\\u0026")) {
		t.Errorf("escaped:\n%s", m.Body)
	}
	was, got := decodeUseNumber(t, seed), decodeUseNumber(t, m.Body)
	if len(got) != len(was) {
		t.Errorf("keys = %v, want %v", got, was)
	}
	for k, v := range was {
		if k != "permissions" && !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
	perms := got["permissions"].(map[string]any)
	if !reflect.DeepEqual(perms["ask"], []any{"mcp(*)"}) {
		t.Errorf("ask = %#v", perms["ask"])
	}
	if !reflect.DeepEqual(perms["allow"], []any{"command(custom)", "command(a && b)"}) || !reflect.DeepEqual(perms["deny"], []any{"read_url(*)", "download_url(*)"}) {
		t.Errorf("permissions = %#v", perms)
	}
	again, err := Hook{}.MergeAutoMode(m.Body, rules)
	if err != nil || again.Changed || !bytes.Equal(again.Body, m.Body) {
		t.Errorf("second merge: %+v %v", again.Changed, err)
	}
	fresh, err := Hook{}.MergeAutoMode(nil, common.AutoModeRules{Allow: []string{"command(x)"}})
	if err != nil || !fresh.Changed {
		t.Fatalf("empty prev: %+v %v", fresh, err)
	}
	if doc := decodeUseNumber(t, fresh.Body); len(doc) != 1 || !reflect.DeepEqual(doc["permissions"], map[string]any{"allow": []any{"command(x)"}}) {
		t.Errorf("empty prev gave %s", fresh.Body)
	}
	for bad, want := range map[string]string{
		`{not json`:                     "do not decode as a JSON object",
		`null`:                          "do not decode as a JSON object",
		`[]`:                            "do not decode as a JSON object",
		`{"hooks":{}}`:                  "top-level hooks key",
		`{"permissions":[]}`:            "permissions is not a JSON object",
		`{"permissions":{"allow":"x"}}`: "permissions.allow is not an array of strings",
		`{"permissions":{"deny":null}}`: "permissions.deny is null",
	} {
		if _, err := (Hook{}).MergeAutoMode([]byte(bad), rules); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("MergeAutoMode(%s) = %v, want %q", bad, err, want)
		}
	}
	if m, err := (Hook{}).MergeAutoMode([]byte(`{"hooks":null}`), rules); err != nil || !m.Changed {
		t.Errorf("null hooks: %+v %v", m, err)
	}
}
