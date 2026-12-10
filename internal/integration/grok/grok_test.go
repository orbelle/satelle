package grok

import (
	"slices"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func TestArgvHasNoSandbox(t *testing.T) {
	bindings := map[string]common.Binding{
		"judge":     {Name: "r", Command: "grok", Tools: []string{"Read", "Grep", "Glob"}, Deny: []string{"Edit"}},
		"performer": {Name: "w", Command: "grok", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write"}},
	}
	wantTools := map[string]string{
		"judge":     "read_file,grep,list_dir",
		"performer": "read_file,grep,list_dir,search_replace,write_file",
	}
	for name, b := range bindings {
		for _, target := range []*common.Target{nil, {Worktree: "/tgt"}} {
			argv, err := Dispatch{}.Argv(common.Request{Binding: b, Target: target})
			if err != nil {
				t.Fatal(err)
			}
			for _, banned := range []string{"--sandbox", "read-only", "workspace", "/tgt"} {
				if slices.Contains(argv, banned) {
					t.Fatalf("%s target=%v argv has %q: %q", name, target != nil, banned, argv)
				}
			}
			if i := slices.Index(argv, "--tools"); i < 0 || argv[i+1] != wantTools[name] {
				t.Fatalf("%s target=%v tools argv %q", name, target != nil, argv)
			}
			i := slices.Index(argv, "--deny")
			if name == "judge" && (i < 0 || argv[i+1] != "search_replace") {
				t.Fatalf("judge target=%v deny argv %q", target != nil, argv)
			}
			if name == "performer" && i >= 0 {
				t.Fatalf("performer target=%v deny argv %q", target != nil, argv)
			}
		}
	}
}

func TestParseEnvelope(t *testing.T) {
	res, err := parse([]byte(`{"text":"hi","usage":{"input_tokens":6435,"cache_read_input_tokens":512,"output_tokens":24},"modelUsage":{"grok-b":{"outputTokens":24}}}`))
	if err != nil || res.Text != "hi" || res.TokensIn != 6947 || res.TokensOut != 24 || res.Model != "grok-b" {
		t.Fatalf("grok %+v %v", res, err)
	}
}
