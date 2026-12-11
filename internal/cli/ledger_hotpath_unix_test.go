//go:build !windows

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func hotPath(t *testing.T, dir string) {
	t.Helper()
	session := `{"session_id":"hot-1","cwd":"` + dir + `"}`
	for _, verb := range []string{"context", "prompt"} {
		if out, err := run(t, session, "hook", verb); err != nil {
			t.Fatalf("hook %s: %v\n%s", verb, err, out)
		}
	}
	edit, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "session_id": "hot-1", "cwd": dir,
		"tool_name": "Edit", "tool_input": map[string]string{"file_path": filepath.Join(dir, "notes", "a.md")}})
	if out, err := run(t, string(edit), "hook", "gate", "--harness", "claude"); err != nil {
		t.Fatalf("hook gate: %v\n%s", err, out)
	}
	id := createID(t, "story", "create", "--title", "hot path", "--workflow", "gated")
	must(t, "story", "list")
	must(t, "story", "get", id)
	must(t, "story", "set", id, "--status", "st-two")
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "story", "set", id, "--status", "st-three")
	must(t, "ledger", "list")
	must(t, "ledger", "list", id, "--json")
	must(t, "ledger", "verify")
	must(t, "ledger", "rebuild")
	if err := os.Remove(filepath.Join(dir, "ok.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestHotPathMakesNoStoreCall(t *testing.T) {
	t.Run("store command", func(t *testing.T) {
		dir := isolate(t)
		must(t, "init")
		writeGatedWorkflow(t, dir)
		calls := recordingStore(t, dir)
		must(t, "validate")
		hotPath(t, dir)
		noStoreCall(t, calls)
		out, err := run(t, "", "ledger", "push")
		if ExitCodeOf(err) != 1 || !strings.Contains(out+err.Error(), "error: unavailable: down") {
			t.Fatalf("push through a down store: %v\n%s", err, out)
		}
		if b, _ := os.ReadFile(calls); !strings.Contains(string(b), "list chains/") {
			t.Fatalf("push made no list call: %q", b)
		}
	})
	t.Run("satelle.dev", func(t *testing.T) {
		srv := fakeserver.Start(t, testToken)
		m := newMachine(t)
		writeGatedWorkflow(t, m.dir)
		must(t, "validate")
		must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
		before := len(srv.Calls())
		hotPath(t, m.dir)
		if got := calledAny(srv, before, storeServices...); len(got) != 0 {
			t.Fatalf("the hot path called the store: %v", got)
		}
		srv.Stop()
		hotPath(t, m.dir)
		if _, err := run(t, "", "ledger", "push"); ExitCodeOf(err) != 1 {
			t.Fatalf("push to an unreachable server: %v", err)
		}
	})
}

func TestHookContextReadsTheLastAutosyncResult(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	calls := recordingStore(t, dir)
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	if err := syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), syncstate.Pass{Store: "cmd", Reason: "1 item(s) not synced: sto_x (diverged at 2)", Forked: []string{"sto_x (diverged at 2)"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, `{"session_id":"hot-1","cwd":"`+dir+`"}`, "hook", "context")
	if err != nil {
		t.Fatalf("hook context: %v\n%s", err, out)
	}
	if !strings.Contains(out, "sto_x (diverged at 2)") || !strings.Contains(out, "satelle ledger status") {
		t.Fatalf("the hook does not name the recorded fork and its fix:\n%s", out)
	}
	noStoreCall(t, calls)
}

func recordTwoForks(t *testing.T) string {
	t.Helper()
	dir := isolate(t)
	must(t, "init")
	calls := recordingStore(t, dir)
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	forks := []syncstate.Fork{
		{Item: "sto_a", Seq: 42, LocalPast: 3, Local: "l1", Store: "s1", State: "diverged at 42"},
		{Item: "sto_b", Seq: 70, LocalPast: 1, Local: "l2", Store: "s2", State: "conflict at 70 (both set status)"},
	}
	if err := syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), syncstate.Pass{Store: "cmd", Reason: "2 item(s) not synced: sto_a (diverged at 42), sto_b (conflict at 70)", Forks: forks}, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { noStoreCall(t, calls) })
	return dir
}

var recordedForkLines = []string{
	"satelle: sto_a diverged from the store at 42: 3 local event(s) past the fork are not in the store; satelle ledger adopt sto_a sets them aside under forks/ and takes the store's chain",
	"satelle: sto_b diverged from the store at 70: 1 local event(s) past the fork are not in the store; satelle ledger adopt sto_b sets them aside under forks/ and takes the store's chain",
}

func TestHookContextNamesEachRecordedFork(t *testing.T) {
	dir := recordTwoForks(t)
	out, err := run(t, `{"session_id":"hot-1","cwd":"`+dir+`"}`, "hook", "context", "--harness", "claude")
	if err != nil {
		t.Fatalf("hook context: %v\n%s", err, out)
	}
	text := hookText(out)
	for _, line := range recordedForkLines {
		if !hasLine(text, line) {
			t.Errorf("session-start context lacks %q:\n%s", line, text)
		}
	}
}

func TestHookPromptNamesEachRecordedFork(t *testing.T) {
	dir := recordTwoForks(t)
	out, err := run(t, `{"session_id":"hot-1","cwd":"`+dir+`"}`, "hook", "prompt", "--harness", "claude")
	if err != nil {
		t.Fatalf("hook prompt: %v\n%s", err, out)
	}
	text := hookText(out)
	for _, line := range recordedForkLines {
		if !hasLine(text, line) {
			t.Errorf("prompt context lacks %q:\n%s", line, text)
		}
	}
	if strings.Contains(text, "satelle doctor:") {
		t.Errorf("the prompt hook ran doctor:\n%s", text)
	}
}

func TestHookContextNamesNoForkWhenNoneRecorded(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	if err := syncstate.RecordPass(config.GlobalDir(), uiRepoRoot(r), syncstate.Pass{Store: "cmd"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"context", "prompt"} {
		out, err := run(t, `{"session_id":"hot-1","cwd":"`+dir+`"}`, "hook", verb, "--harness", "claude")
		if err != nil {
			t.Fatalf("hook %s: %v\n%s", verb, err, out)
		}
		if strings.Contains(hookText(out), "diverged from the store") {
			t.Errorf("hook %s names a fork none was recorded:\n%s", verb, out)
		}
	}
}
