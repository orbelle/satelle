package grok

import (
	"slices"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func setForeign(t *testing.T, v bool) {
	t.Helper()
	prev := foreignSandbox
	foreignSandbox = func() bool { return v }
	t.Cleanup(func() { foreignSandbox = prev })
}

func TestArgvTargetSandbox(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		setForeign(t, foreign)
		req := common.Request{Binding: common.Binding{Name: "r", Command: "grok", Tools: []string{"Read", "Grep", "Glob"}, Deny: []string{"Edit"}}}
		argv, err := Dispatch{}.Argv(req)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(argv, "--sandbox") {
			t.Fatalf("foreign=%v self argv %q", foreign, argv)
		}
		req.Target = &common.Target{Worktree: "/tgt"}
		argv, err = Dispatch{}.Argv(req)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(argv, "/tgt") || slices.Contains(argv, "workspace") {
			t.Fatalf("foreign=%v target argv %q", foreign, argv)
		}
		if i := slices.Index(argv, "--tools"); i < 0 || argv[i+1] != "read_file,grep,list_dir" {
			t.Fatalf("foreign=%v tools argv %q", foreign, argv)
		}
		if i := slices.Index(argv, "--deny"); i < 0 || argv[i+1] != "search_replace" {
			t.Fatalf("foreign=%v deny argv %q", foreign, argv)
		}
		i := slices.Index(argv, "--sandbox")
		if foreign && i >= 0 {
			t.Fatalf("foreign target argv %q", argv)
		}
		if !foreign && (i < 0 || argv[i+1] != "read-only") {
			t.Fatalf("target argv %q", argv)
		}
	}
}

func TestWithoutEnv(t *testing.T) {
	if got := withoutEnv(nil, grokSandboxEnv...); got != nil {
		t.Fatalf("nil in: %q", got)
	}
	if got := withoutEnv([]string{"GROK_SANDBOX=x"}, grokSandboxEnv...); got == nil || len(got) != 0 {
		t.Fatalf("only grok vars: %#v", got)
	}
	in := []string{"GROK_SANDBOX=a", "GROK_SANDBOXX=1", "__GROK_INSIDE_BWRAP=1", "MY__GROK_INSIDE_BWRAP=1", "KEEP"}
	orig := slices.Clone(in)
	got := withoutEnv(in, grokSandboxEnv...)
	if !slices.Equal(got, []string{"GROK_SANDBOXX=1", "MY__GROK_INSIDE_BWRAP=1", "KEEP"}) {
		t.Fatalf("filtered %q", got)
	}
	if !slices.Equal(in, orig) {
		t.Fatalf("input changed %q", in)
	}
}

func TestParseEnvelope(t *testing.T) {
	res, err := parse([]byte(`{"text":"hi","usage":{"input_tokens":6435,"cache_read_input_tokens":512,"output_tokens":24},"modelUsage":{"grok-b":{"outputTokens":24}}}`))
	if err != nil || res.Text != "hi" || res.TokensIn != 6947 || res.TokensOut != 24 || res.Model != "grok-b" {
		t.Fatalf("grok %+v %v", res, err)
	}
}
