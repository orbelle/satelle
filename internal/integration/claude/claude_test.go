package claude

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func TestArgvTarget(t *testing.T) {
	self := common.Request{Binding: common.Binding{Name: "r", Command: "claude", Tools: []string{"Read", "Grep", "Glob"}}, System: "s"}
	selfArgv, err := Dispatch{}.Argv(self)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(selfArgv, "--restricted") || slices.Contains(selfArgv, "--setting-sources") || slices.Contains(selfArgv, "--add-dir") {
		t.Fatalf("self argv %q", selfArgv)
	}
	read := self
	read.Target = &common.Target{ReadDirs: []string{"/tgt", "/rec"}}
	argv, err := Dispatch{}.Argv(read)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--setting-sources user --restricted --add-dir /tgt --add-dir /rec --append-system-prompt s") || slices.Contains(argv, "--settings") {
		t.Fatalf("read-only target argv %q", argv)
	}
	write := read
	write.Binding.Tools = []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}
	argv, err = Dispatch{}.Argv(write)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(argv, "--settings")
	if i < 0 || argv[i+1] != TargetSandbox {
		t.Fatalf("bash target argv %q", argv)
	}
	var doc struct {
		Sandbox struct {
			Enabled                  bool     `json:"enabled"`
			AllowUnsandboxedCommands *bool    `json:"allowUnsandboxedCommands"`
			ExcludedCommands         []string `json:"excludedCommands"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(argv[i+1]), &doc); err != nil {
		t.Fatal(err)
	}
	s := doc.Sandbox
	if !s.Enabled || s.AllowUnsandboxedCommands == nil || *s.AllowUnsandboxedCommands || s.ExcludedCommands == nil || len(s.ExcludedCommands) != 0 {
		t.Fatalf("sandbox settings %+v", s)
	}
	on := Dispatch{}.Confinement().OnRead
	if !slices.Equal(on.Paths, []string{".claude/rules"}) || !slices.Equal(on.Nested, []string{"CLAUDE.md", "AGENTS.md"}) || !slices.Equal(on.Anywhere, []string{"CLAUDE.local.md"}) {
		t.Fatalf("OnRead %+v", on)
	}
}

func TestParseEnvelope(t *testing.T) {
	res, err := parse([]byte(`{"type":"result","subtype":"success","is_error":false,"result":"ok","usage":{"input_tokens":22,"cache_creation_input_tokens":11000,"cache_read_input_tokens":2500,"output_tokens":300},"modelUsage":{"claude-x":{"outputTokens":300}}}`))
	if err != nil || res.Text != "ok" || res.TokensIn != 13522 || res.TokensOut != 300 || res.Model != "claude-x" {
		t.Fatalf("claude %+v %v", res, err)
	}
	if _, err := parse([]byte(`{"subtype":"error_max_turns","is_error":true}`)); err == nil {
		t.Fatal("error envelope accepted")
	}
}

func TestMergeAutoModeClaude(t *testing.T) {
	prev := []byte(`{"theme":"dark","permissions":{"allow":["Bash(ls)"]},"hooks":{"Stop":[]},"big":12345678901234567890,"autoMode":{"soft_deny":["keep me"],"environment":["$defaults","old"]}}`)
	lines := []string{"Run satelle --session <session> && check > out", "Second line."}
	m, err := Hook{}.MergeAutoMode(prev, common.AutoModeRules{Lines: lines})
	if err != nil || !m.Changed {
		t.Fatalf("MergeAutoMode = %v, %v", m.Changed, err)
	}
	if !slices.Equal(m.Added, lines) || !slices.Equal(m.Removed, []string{"old"}) {
		t.Errorf("added = %q, removed = %q", m.Added, m.Removed)
	}
	body := m.Body
	for _, esc := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if strings.Contains(string(body), esc) {
			t.Errorf("output escapes %s:\n%s", esc, body)
		}
	}
	decode := func(b []byte) map[string]any {
		t.Helper()
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatalf("decode: %v\n%s", err, b)
		}
		return m
	}
	was, got := decode(prev), decode(body)
	if len(got) != len(was) {
		t.Errorf("top-level keys = %v, want %v", got, was)
	}
	for k, v := range was {
		if k == "autoMode" {
			continue
		}
		if !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
	am := got["autoMode"].(map[string]any)
	if !reflect.DeepEqual(am["soft_deny"], was["autoMode"].(map[string]any)["soft_deny"]) {
		t.Errorf("soft_deny = %#v", am["soft_deny"])
	}
	var env []string
	for _, v := range am["environment"].([]any) {
		env = append(env, v.(string))
	}
	if want := append([]string{"$defaults"}, lines...); !slices.Equal(env, want) {
		t.Errorf("environment = %q, want %q", env, want)
	}
	if again, err := (Hook{}).MergeAutoMode(body, common.AutoModeRules{Lines: lines}); err != nil || again.Changed || string(again.Body) != string(body) {
		t.Errorf("second merge = %v, %v", again.Changed, err)
	}
	f, err := Hook{}.MergeAutoMode(nil, common.AutoModeRules{Lines: []string{"x"}})
	if err != nil || !f.Changed || !slices.Equal(f.Added, []string{"x"}) || len(f.Removed) != 0 {
		t.Fatalf("empty prev: %+v, %v", f, err)
	}
	fresh := f.Body
	if m := decode(fresh); len(m) != 1 || len(m["autoMode"].(map[string]any)) != 1 {
		t.Errorf("empty prev gave %s", fresh)
	}
	r, err := Hook{}.MergeAutoMode(body, common.AutoModeRules{Lines: []string{"Second line."}})
	if err != nil {
		t.Fatal(err)
	}
	reordered := r.Body
	if strings.Contains(string(reordered), "check > out") || strings.Contains(string(reordered), `"old"`) {
		t.Errorf("old lines left behind:\n%s", reordered)
	}
	for _, bad := range []string{`not json`, `[1,2]`, `{"autoMode":"string"}`, `null`} {
		if _, err := (Hook{}).MergeAutoMode([]byte(bad), common.AutoModeRules{Lines: lines}); err == nil {
			t.Errorf("MergeAutoMode(%s): no error", bad)
		}
	}
}

func TestAssessAutoModeUnavailable(t *testing.T) {
	a, err := Hook{}.AssessAutoMode(common.AssessInput{Commands: []common.Sourced{{Value: "go", Source: "x.sh:1"}}})
	if !errors.Is(err, common.ErrAssessUnavailable) || a.Body != nil || err.Error() != "claude is unavailable for assess" {
		t.Errorf("AssessAutoMode = (%+v, %v), want claude is unavailable for assess", a, err)
	}
}
