//go:build integration && !windows

package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeChat struct {
	mu       sync.Mutex
	commands []string
	results  []string
	paths    []string
}

func (f *fakeChat) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	f.mu.Unlock()
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var tools []string
	for _, m := range req.Messages {
		if m.Role == "tool" {
			tools = append(tools, string(m.Content))
		}
	}
	f.mu.Lock()
	f.results = tools
	f.mu.Unlock()
	n := len(tools)
	var delta, final map[string]any
	reason := "stop"
	if n < len(f.commands) {
		args, _ := json.Marshal(map[string]string{"command": f.commands[n]})
		call := map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", n+1), "type": "function",
			"function": map[string]any{"name": "bash", "arguments": string(args)}}
		delta = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{call}}
		final = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{call}}
		reason = "tool_calls"
	} else {
		delta = map[string]any{"role": "assistant", "content": "done"}
		final = map[string]any{"role": "assistant", "content": "done"}
	}
	usage := map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "chatcmpl-1", "object": "chat.completion", "created": 1, "model": "fake-model",
			"choices": []any{map[string]any{"index": 0, "message": final, "finish_reason": reason}}, "usage": usage})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(v map[string]any) {
		v["id"], v["object"], v["created"], v["model"] = "chatcmpl-1", "chat.completion.chunk", 1, "fake-model"
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	chunk(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}})
	chunk(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": reason}}, "usage": usage})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestPiPerformerIsDeniedTheItemMovingCommands(t *testing.T) {
	t.Parallel()
	pi, err := exec.LookPath("pi")
	if err != nil {
		t.Skip("pi is not installed")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	s := newSandbox(t)
	agentDir := t.TempDir()
	tmp := t.TempDir()
	s.env["PI_CODING_AGENT_DIR"] = agentDir
	s.env["PI_OFFLINE"] = "1"
	s.env["PI_SKIP_VERSION_CHECK"] = "1"
	s.env["TMPDIR"] = tmp

	fake := t.TempDir()
	calls := filepath.Join(t.TempDir(), "path-satelle-calls")
	writeFile(t, filepath.Join(fake, "satelle"), "#!/bin/sh\necho \"$*\" >> "+calls+"\nexec "+satelleBin+" \"$@\"\n", 0o755)
	s.path = append(s.path, fake)

	s.must("init")
	s.write(".satelle/workflows/handwork.toml", handworkWorkflow)
	s.write(".satelle/agents.toml", "[agents.hands]\ncommand = \"pi\"\nmodel = \"fake/fake-model\"\ntools = [\"Read\", \"Grep\", \"Glob\", \"Edit\", \"Write\", \"Bash\"]\n")
	s.write(".satelle/skills/work.md", "---\nname: work\n---\nDo the work.\n")
	s.git("add", "-A")
	s.git("commit", "-q", "-m", "config")
	s.pushMain()
	s.must("validate")
	s.env["SATELLE_SESSION"] = "driver"

	id := s.create("story", "--title", "pi hands", "--workflow", "handwork").ID
	s.must("story", "set", id, "--status", "doing")
	moves := len(s.ledger(id, "item.transitioned"))

	chat := &fakeChat{commands: []string{
		"satelle story set " + id + " --status finished",
		"satelle task set t_00000001 --status done",
		"satelle execution set ex_00000001 --status done",
		"env satelle story set " + id + " --status finished",
		`CMD="satelle story"; $CMD set ` + id + " --status finished",
		"echo ran > pi-marker.txt",
	}}
	srv := httptest.NewServer(chat)
	t.Cleanup(srv.Close)
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"fake": map[string]any{
		"baseUrl": srv.URL + "/v1", "api": "openai-completions", "apiKey": "fake-key",
		"models": []any{map[string]any{"id": "fake-model"}},
	}}})
	writeFile(t, filepath.Join(agentDir, "models.json"), string(models), 0o644)

	r := s.run("story", "perform", id)
	if r.code != 0 {
		t.Fatalf("perform with %s: exit %d\n%s%s\nserver paths %v", pi, r.code, r.out, r.err, chat.paths)
	}

	if got := s.get(id).Status; got != "doing" {
		t.Errorf("status %q after the run, want doing", got)
	}
	if n := len(s.ledger(id, "item.transitioned")); n != moves {
		t.Errorf("item.transitioned events went from %d to %d", moves, n)
	}
	chat.mu.Lock()
	results := append([]string{}, chat.results...)
	chat.mu.Unlock()
	if len(results) != len(chat.commands) {
		t.Fatalf("%d tool results, want %d: %v", len(results), len(chat.commands), results)
	}
	for i, res := range results[:5] {
		if !strings.Contains(res, "may not run") {
			t.Errorf("tool result %d for %q was not refused: %s", i+1, chat.commands[i], res)
		}
	}
	if b, err := os.ReadFile(filepath.Join(s.dir, "pi-marker.txt")); err != nil || strings.TrimSpace(string(b)) != "ran" {
		t.Errorf("the harmless command did not run: %q %v (result %s)", b, err, results[5])
	}
	if b, err := os.ReadFile(calls); err == nil {
		t.Errorf("the satelle on PATH was invoked:\n%s", b)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "satelle-pi-*")); len(left) > 0 {
		t.Errorf("guard dirs left behind: %v", left)
	}
}
