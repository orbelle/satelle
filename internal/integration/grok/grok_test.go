package grok

import (
	"errors"
	"slices"
	"strings"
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

func TestDaemonCause(t *testing.T) {
	for _, tc := range []struct {
		name, text, log string
		ok              bool
	}{
		{"log in parens", "grok: the new daemon did not start (log: /h/.grok/agent-host/daemon-logs/daemon-1-ab.log)", "/h/.grok/agent-host/daemon-logs/daemon-1-ab.log", true},
		{"its log is, trailing dot", "could not start the Grok process managing the background service. Its log is /tmp/x/daemon-2-cd.log.", "/tmp/x/daemon-2-cd.log", true},
		{"its log is, trailing comma", "could not start the grok process managing the background service; its log is /tmp/x/d.log, see it", "/tmp/x/d.log", true},
		{"bare daemon-logs path", "Grok's background service exited: see /home/u/.grok/agent-host/daemon-logs/daemon-3-ef.log", "/home/u/.grok/agent-host/daemon-logs/daemon-3-ef.log", true},
		{"did not listen, no path", "the Grok process managing the background service did not listen at /run/x.sock", daemonLogDir, true},
		{"still waiting, no path", "grok: still waiting for Grok's background service to start (12s)", daemonLogDir, true},
		{"other failure", "Error: not signed in", "", false},
		{"log path without daemon words", "see /home/u/.grok/agent-host/daemon-logs/daemon-3-ef.log", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, ok := daemonCause(tc.text)
			if ok != tc.ok || log != tc.log {
				t.Fatalf("daemonCause = %q, %v; want %q, %v", log, ok, tc.log, tc.ok)
			}
		})
	}
}

func TestDiagnoseNamesTheDaemonAndItsLog(t *testing.T) {
	d, ok := Dispatch{}.Diagnose("grok: exit status 1: the new daemon did not start (log: /tmp/x/daemon-9-ab.log)")
	if !ok {
		t.Fatal("not diagnosed")
	}
	for _, w := range []string{"did not start", "/tmp/x/daemon-9-ab.log"} {
		if !strings.Contains(d.Problem, w) {
			t.Errorf("problem %q lacks %q", d.Problem, w)
		}
	}
	for _, w := range []string{"/tmp/x/daemon-9-ab.log", "sandbox", "satelle doctor"} {
		if !strings.Contains(d.Fix, w) {
			t.Errorf("fix %q lacks %q", d.Fix, w)
		}
	}
	if strings.Contains(d.Problem, "sign in") {
		t.Errorf("problem %q says sign in", d.Problem)
	}
	d, ok = Dispatch{}.Diagnose("grok: still waiting for Grok's background service to start (30s)")
	if !ok || !strings.Contains(d.Fix, "newest daemon-<pid>-<hex>.log under "+daemonLogDir) {
		t.Fatalf("no-path diagnosis %+v %v", d, ok)
	}
	wrapped := daemonFailure([]byte("grok: the new daemon did not start (log: /tmp/x/daemon-8-ef.log)"), errors.New("grok: exit status 1: "))
	d, ok = Dispatch{}.Diagnose(wrapped.Error())
	if !ok || !strings.Contains(d.Problem, "/tmp/x/daemon-8-ef.log") || !strings.Contains(d.Fix, "/tmp/x/daemon-8-ef.log") {
		t.Fatalf("diagnosis of the wrapped stdout-only failure %+v %v", d, ok)
	}
	wrapped = daemonFailure([]byte("grok: still waiting for Grok's background service to start (30s)"), errors.New("grok: exit status 1: "))
	d, ok = Dispatch{}.Diagnose(wrapped.Error())
	if !ok || !strings.Contains(d.Fix, "newest daemon-<pid>-<hex>.log under "+daemonLogDir) {
		t.Fatalf("diagnosis of the wrapped no-path failure %+v %v", d, ok)
	}
	if _, ok := (Dispatch{}).Diagnose("grok: exit status 1: Error: not signed in"); ok {
		t.Fatal("diagnosed a sign-in failure as the daemon")
	}
}
