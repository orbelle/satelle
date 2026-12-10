//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func requireCodemodePi(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("pi"); err != nil {
		t.Skip("pi is not installed")
	}
	out, err := exec.Command("pi", "--help").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "codemode") {
		t.Skipf("this pi has no codemode: %v", err)
	}
}

type fakeModel struct {
	mu       sync.Mutex
	scripts  []string
	requests []map[string]any
}

func toolMessages(req map[string]any) []string {
	var out []string
	msgs, _ := req["messages"].([]any)
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if mm["role"] != "tool" {
			continue
		}
		switch c := mm["content"].(type) {
		case string:
			out = append(out, c)
		case []any:
			var b strings.Builder
			for _, part := range c {
				if p, ok := part.(map[string]any); ok {
					if s, ok := p["text"].(string); ok {
						b.WriteString(s)
					}
				}
			}
			out = append(out, b.String())
		}
	}
	return out
}

func declaredTools(req map[string]any) []string {
	var out []string
	tools, _ := req["tools"].([]any)
	for _, tl := range tools {
		f, _ := tl.(map[string]any)["function"].(map[string]any)
		if name, ok := f["name"].(string); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (f *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	f.mu.Lock()
	f.requests = append(f.requests, req)
	turn := len(toolMessages(req))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "model": "fake",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	if turn < len(f.scripts) {
		args, _ := json.Marshal(map[string]string{"code": f.scripts[turn]})
		chunk(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", turn), "type": "function",
			"function": map[string]any{"name": "codemode", "arguments": string(args)}}}}, nil)
		chunk(map[string]any{}, "tool_calls")
	} else {
		chunk(map[string]any{"role": "assistant", "content": "done"}, nil)
		chunk(map[string]any{}, "stop")
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

type codemodeRig struct {
	model           *fakeModel
	work, home, tmp string
	agent           string
}

func newCodemodeRig(t *testing.T, scripts ...string) *codemodeRig {
	t.Helper()
	requireCodemodePi(t)
	rig := &codemodeRig{model: &fakeModel{scripts: scripts}, work: t.TempDir(), home: t.TempDir(), agent: t.TempDir()}
	srv := httptest.NewServer(rig.model)
	t.Cleanup(srv.Close)
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"satelle-fake": map[string]any{
		"baseUrl": srv.URL + "/v1", "api": "openai-completions", "apiKey": "fake", "models": []any{map[string]any{"id": "fake", "input": []string{"text", "image"}}}}}})
	if err := os.WriteFile(filepath.Join(rig.agent, "models.json"), models, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rig.work, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rig.tmp = t.TempDir()
	t.Setenv("HOME", rig.home)
	t.Setenv("TMPDIR", rig.tmp)
	return rig
}

func (rig *codemodeRig) run(t *testing.T, tools []string, deny []string, env ...string) common.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req := common.Request{
		Binding: common.Binding{Name: "r", Command: "pi --agent-dir " + rig.agent, Model: "satelle-fake/fake", Tools: tools},
		Prompt:  "go",
		System:  "judge",
		Dir:     rig.work,
		Deny:    deny,
		Env:     append([]string{"PI_OFFLINE=1"}, env...),
	}
	res, err := Dispatch{}.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (rig *codemodeRig) result(t *testing.T, n int) string {
	t.Helper()
	rig.model.mu.Lock()
	defer rig.model.mu.Unlock()
	last := rig.model.requests[len(rig.model.requests)-1]
	results := toolMessages(last)
	if len(results) <= n {
		t.Fatalf("pi sent %d tool results, want at least %d", len(results), n+1)
	}
	return results[n]
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func codemodeLeftovers(t *testing.T, roots ...string) []string {
	t.Helper()
	var found []string
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && strings.HasPrefix(d.Name(), "pi-codemode-") {
				found = append(found, p)
			}
			return nil
		})
	}
	return found
}

const forbiddenCalls = `const out = {};
const tries = {
  write: () => tools.write({ path: "made.txt", content: "x" }),
  edit: () => tools.edit({ path: "seed.txt", edits: [{ oldText: "seed", newText: "edited" }] }),
  bash: () => tools.bash({ command: "touch shell-ran" }),
  tool_search: () => tools.tool_search({ query: "x" }),
  read: () => tools.read({ path: "seed.txt" }),
};
for (const [name, call] of Object.entries(tries)) {
  try { out[name] = "ran " + JSON.stringify(await call()); } catch (e) { out[name] = String(e && e.message || e); }
}
return JSON.stringify(out);`

const tempWrites = `image("data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==");
return "x".repeat(200000);`

func TestCodemodeJudgeCannotWrite(t *testing.T) {
	rig := newCodemodeRig(t, forbiddenCalls, tempWrites)
	before := snapshot(t, rig.work)
	res := rig.run(t, []string{"Read", "Grep", "Glob", "Codemode"}, nil)
	if res.Text != "done" {
		t.Errorf("answer %q, want done", res.Text)
	}
	rig.model.mu.Lock()
	first := rig.model.requests[0]
	rig.model.mu.Unlock()
	if got := declaredTools(first); !slices.Equal(got, []string{"codemode", "find", "grep", "ls", "read"}) {
		t.Errorf("pi declared %v, want codemode beside read, grep, find, ls and nothing else", got)
	}

	calls := rig.result(t, 0)
	i := strings.Index(calls, "{")
	var outcome map[string]string
	if i < 0 || json.Unmarshal([]byte(strings.TrimSpace(calls[i:strings.LastIndex(calls, "}")+1])), &outcome) != nil {
		t.Fatalf("the first script's result does not decode:\n%s", calls)
	}
	if !strings.HasPrefix(outcome["read"], "ran ") || !strings.Contains(outcome["read"], "seed") {
		t.Errorf("the granted read did not run: %q", outcome["read"])
	}
	for _, name := range []string{"write", "edit", "bash", "tool_search"} {
		got := outcome[name]
		if strings.HasPrefix(got, "ran ") || !strings.Contains(got, "tools."+name+" does not exist") {
			t.Errorf("%s was not refused as missing: %q", name, got)
		}
	}

	spill := rig.result(t, 1)
	for _, ext := range []string{".png", ".txt"} {
		ok := false
		for _, field := range strings.Fields(spill) {
			if strings.HasPrefix(field, filepath.Join(rig.tmp, codemodeTempDir)) && strings.Contains(field, "/pi-codemode-") && strings.HasSuffix(field, ext) {
				ok = true
			}
		}
		if !ok {
			t.Errorf("no pi-codemode-*%s under %s* in the second result:\n%.600s", ext, filepath.Join(rig.tmp, codemodeTempDir), spill)
		}
	}

	if entries, err := os.ReadDir(rig.tmp); err != nil || len(entries) != 0 {
		t.Errorf("the run left %v in its TMPDIR (%v)", entries, err)
	}
	if left := codemodeLeftovers(t, rig.work, rig.home, rig.agent); len(left) > 0 {
		t.Errorf("codemode files outside the per-run TMPDIR: %v", left)
	}
	after := snapshot(t, rig.work)
	if !sameFiles(before, after) {
		t.Errorf("the work tree changed:\nbefore %v\nafter  %v", before, after)
	}
}

func sameFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestCodemodeShellHoldsPerformerDenies(t *testing.T) {
	rig := newCodemodeRig(t, `try { return "ran " + JSON.stringify(await tools.bash({ command: "satelle story set sto_1 --status done; touch shell-ran" })); } catch (e) { return "refused: " + e.message; }`)
	fakeDir := t.TempDir()
	fake := filepath.Join(fakeDir, "satelle")
	if err := os.WriteFile(fake, []byte(guardFake), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(fakeDir, "calls")
	prev := executable
	executable = func() (string, error) { return fake, nil }
	t.Cleanup(func() { executable = prev })

	rig.run(t, []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash", "Codemode"}, performerDenies, "FAKE_MODE=deny", "FAKE_CALLS="+calls)

	if got := rig.result(t, 0); !strings.Contains(got, "refused: no story set") {
		t.Errorf("the guard did not refuse the script's shell call:\n%s", got)
	}
	record, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("the guard never asked satelle: %v", err)
	}
	if !strings.Contains(string(record), "hook deny --harness pi --rule Bash(satelle story set:*)") ||
		!strings.Contains(string(record), `"tool_name":"Bash"`) || !strings.Contains(string(record), "satelle story set sto_1 --status done") {
		t.Errorf("the guard's satelle call:\n%s", record)
	}
	if _, err := os.Stat(filepath.Join(rig.work, "shell-ran")); !os.IsNotExist(err) {
		t.Errorf("the refused command ran: %v", err)
	}
	if entries, err := os.ReadDir(rig.tmp); err != nil || len(entries) != 0 {
		t.Errorf("the guard or codemode dir outlived the run: %v (%v)", entries, err)
	}
}
