//go:build !windows

package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/logsread"
)

func fake(t *testing.T, name, body string) (path, argvFile, stdinFile string) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(dir, name)
	argvFile, stdinFile = filepath.Join(dir, "argv"), filepath.Join(dir, "stdin")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argvFile + "\n" + body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, argvFile, stdinFile
}

func read(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDispatchClaude(t *testing.T) {
	bin, argvFile, stdinFile := fake(t, "claude", "cat > STDIN\necho '{\"result\":\"done\",\"usage\":{\"input_tokens\":5,\"output_tokens\":7}}'\n")
	os.WriteFile(bin, []byte(strings.Replace(read(t, bin), "STDIN", stdinFile, 1)), 0o755)
	b := Binding{Name: "w", Command: bin, Model: "m9", Tools: []string{"Read", "Bash"}}
	res, err := Runner{}.Dispatch(context.Background(), Perform, Request{Binding: b, Prompt: "the work", System: "skill"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "done" || res.TokensIn != 5 || res.TokensOut != 7 || res.Model != "m9" || res.Duration <= 0 {
		t.Fatalf("result %+v", res)
	}
	argv := read(t, argvFile)
	if !strings.Contains(argv, "Bash(satelle story set:*),Bash(satelle task set:*),Bash(satelle execution set:*)") {
		t.Fatalf("performer denies missing:\n%s", argv)
	}
	if read(t, stdinFile) != "the work" {
		t.Fatal("prompt not on stdin")
	}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, Request{Binding: b}); err == nil {
		t.Fatal("judge with a shell grant was dispatched")
	}
	b.Tools = []string{"Read"}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, Request{Binding: b}); err != nil {
		t.Fatal(err)
	}
	b.Placement = "cloud"
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, Request{Binding: b}); err == nil {
		t.Fatal("cloud placement dispatched locally")
	}
}

func TestDispatchGrok(t *testing.T) {
	bin, argvFile, _ := fake(t, "grok", `prev=
for a in "$@"; do [ "$prev" = "--prompt-file" ] && cp "$a" "`+"${0%/*}"+`/prompt" && printf '%s' "$a" > "`+"${0%/*}"+`/promptpath"; prev=$a; done
echo '{"text":"{\"verdict\":\"accept\"}","usage":{"input_tokens":1,"output_tokens":2}}'
`)
	dir := filepath.Dir(bin)
	b := Binding{Name: "r", Command: bin, Tools: []string{"Read", "Grep"}}
	prompt := strings.Repeat("judge this record line\n", 300<<10/23)
	res, err := Runner{}.Dispatch(context.Background(), Judge, Request{Binding: b, Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != `{"verdict":"accept"}` || res.TokensOut != 2 {
		t.Fatalf("result %+v", res)
	}
	if got := read(t, filepath.Join(dir, "prompt")); got != prompt {
		t.Fatalf("the fake read %d bytes from --prompt-file, want %d", len(got), len(prompt))
	}
	if strings.Contains(read(t, argvFile), "judge this record line") {
		t.Fatal("the prompt is in argv")
	}
	if _, err := os.Stat(read(t, filepath.Join(dir, "promptpath"))); !os.IsNotExist(err) {
		t.Fatal("the prompt file outlived the run")
	}
}

func TestDispatchPi(t *testing.T) {
	bin, argvFile, _ := fake(t, "pi", `while IFS= read -r line; do
  case "$line" in
    *'"type":"prompt"'*)
      echo '{"type":"response","id":"satelle-prompt","command":"prompt","success":true}'
      echo '{"type":"extension_ui_request","id":"u1","method":"confirm"}'
      echo '{"type":"message_end","message":{"role":"assistant","provider":"prov","model":"m1","content":[{"type":"text","text":"interim"}]}}'
      echo '{"type":"agent_settled"}';;
    *get_last_assistant_text*) echo '{"type":"response","id":"satelle-text","success":true,"data":{"text":"final"}}';;
    *get_session_stats*) echo '{"type":"response","id":"satelle-stats","success":true,"data":{"tokens":{"input":3,"output":4,"cacheRead":1,"cacheWrite":0}}}';;
  esac
done
`)
	b := Binding{Name: "r", Command: bin, Tools: []string{"Read"}}
	res, err := Runner{}.Dispatch(context.Background(), Judge, Request{Binding: b, Prompt: "p", System: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "final" || res.TokensIn != 4 || res.TokensOut != 4 || res.Model != "prov/m1" {
		t.Fatalf("result %+v", res)
	}
	if argv := read(t, argvFile); !strings.Contains(argv, "--mode\nrpc\n") || !strings.Contains(argv, "--tools\nread\n") {
		t.Fatalf("argv %s", argv)
	}
}

func TestCancelKillsProcessGroup(t *testing.T) {
	bin, _, _ := fake(t, "claude", "sleep 30\necho '{}'\n")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Runner{}.Dispatch(ctx, Judge, Request{Binding: Binding{Name: "r", Command: bin}})
	if err == nil {
		t.Fatal("cancelled run succeeded")
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("cancel took %v", time.Since(start))
	}
}

const fakePi = `while IFS= read -r line; do
  case "$line" in
    *'"type":"prompt"'*)
      echo '{"type":"response","id":"satelle-prompt","command":"prompt","success":true}'
      echo '{"type":"message_end","message":{"role":"assistant","provider":"prov","model":"m1","content":[{"type":"text","text":"interim"}]}}'
      echo '{"type":"agent_settled"}';;
    *get_last_assistant_text*) echo '{"type":"response","id":"satelle-text","success":true,"data":{"text":"final"}}';;
    *get_session_stats*) echo '{"type":"response","id":"satelle-stats","success":true,"data":{"tokens":{"input":3,"output":4}}}'; echo "pi says bye" >&2;;
  esac
done
`

const recordPiEnv = "env > \"${0%/*}/env\"\ntouch \"$TMPDIR/pi-codemode-1.png\"\n"

func recordedEnv(t *testing.T, path string) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, line := range strings.Split(read(t, path), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			env[k] = v
		}
	}
	return env
}

func TestDispatchPiCodemode(t *testing.T) {
	bin, argvFile, _ := fake(t, "pi", recordPiEnv+fakePi)
	envFile := filepath.Join(filepath.Dir(bin), "env")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	keys := []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY"}
	for i, k := range keys {
		t.Setenv(k, fmt.Sprintf("sign-in-value-%04d", i))
	}
	others := []string{"XAI_API_KEY", "HF_TOKEN", "AWS_SECRET_ACCESS_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	for _, k := range others {
		t.Setenv(k, "other-sign-in-value")
	}
	run := func(model string, tools ...string) map[string]string {
		t.Helper()
		b := Binding{Name: "r", Command: bin, Model: model, Tools: tools}
		if _, err := (Runner{}).Dispatch(context.Background(), Judge, Request{Binding: b, Prompt: "p", System: "s"}); err != nil {
			t.Fatal(err)
		}
		return recordedEnv(t, envFile)
	}

	env := run("anthropic/m", "Read", "Grep", "Glob", "Codemode")
	if argv := read(t, argvFile); !strings.Contains(argv, "--tools\nread,grep,find,ls,codemode\n") || !strings.Contains(argv, "--extension\nbuiltin:codemode\n") {
		t.Fatalf("argv %s", argv)
	}
	for _, k := range keys {
		if _, ok := env[k]; ok != (k == "ANTHROPIC_API_KEY") {
			t.Errorf("model anthropic/m: %s passed = %v", k, ok)
		}
	}
	for _, k := range others {
		if _, ok := env[k]; ok {
			t.Errorf("a codemode run outside a target keeps %s", k)
		}
	}
	if env[config.WorkerEnv] != "judge" || env["HOME"] == "" {
		t.Errorf("a codemode run lost its worker role or HOME: %v", env)
	}
	dir := env["TMPDIR"]
	if filepath.Dir(dir) != tmp || !strings.HasPrefix(filepath.Base(dir), "satelle-pi-codemode-") {
		t.Fatalf("TMPDIR %q, want a satelle-pi-codemode-* dir under %s", dir, tmp)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the per-run TMPDIR %s outlived the run: %v", dir, err)
	}

	env = run("satelle-fake/fake", "Read", "Grep", "Glob", "Codemode")
	for _, k := range keys {
		if _, ok := env[k]; ok {
			t.Errorf("model satelle-fake/fake: %s passed", k)
		}
	}

	env = run("anthropic/m", "Read", "Grep", "Glob")
	for _, k := range append(keys, others...) {
		if _, ok := env[k]; !ok {
			t.Errorf("a grant without Codemode lost %s", k)
		}
	}
	if env["TMPDIR"] != tmp {
		t.Errorf("a grant without Codemode ran with TMPDIR %q, want %s", env["TMPDIR"], tmp)
	}
}

func TestDispatchLogPi(t *testing.T) {
	bin, _, _ := fake(t, "pi", fakePi)
	logs := t.TempDir()
	path := logsread.DispatchPath(logs, "r", "sto_1", time.Now().UnixNano())
	b := Binding{Name: "r", Command: bin, Tools: []string{"Read"}}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, Request{Binding: b, Prompt: "p", System: "s", Log: path}); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	want := []string{
		"argv: [",
		`> {"id":"satelle-prompt","message":"p","type":"prompt"}`,
		`< {"type":"response","id":"satelle-prompt"`,
		`< {"type":"message_end"`,
		`< {"type":"agent_settled"}`,
		`> {"id":"satelle-text","type":"get_last_assistant_text"}`,
		`< {"type":"response","id":"satelle-text"`,
		`< {"type":"response","id":"satelle-stats"`,
		"stderr: pi says bye",
	}
	at := 0
	for _, w := range want {
		i := strings.Index(got[at:], w)
		if i < 0 {
			t.Fatalf("log lacks %q after offset %d:\n%s", w, at, got)
		}
		at += i + len(w)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %v %v", fi, err)
	}
	if f, ok, err := logsread.Select(logs, "sto_1", "r"); err != nil || !ok || f.Path != path {
		t.Fatalf("satelle logs does not find it: %+v %v %v", f, ok, err)
	}
}

func TestDispatchLogClaude(t *testing.T) {
	bin, _, _ := fake(t, "claude", "cat >/dev/null\necho '{\"result\":\"done\",\"usage\":{\"input_tokens\":5,\"output_tokens\":7}}'\necho oops >&2\n")
	path := logsread.DispatchPath(t.TempDir(), "c", "sto_1", 1)
	b := Binding{Name: "c", Command: bin, Tools: []string{"Read"}}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, Request{Binding: b, Prompt: "p", Log: path}); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	if !strings.HasPrefix(got, "satelle: read bound: ") || !strings.Contains(got, "\nargv: [") || !strings.Contains(got, `< {"result":"done"`) || !strings.Contains(got, "stderr: oops") {
		t.Fatalf("log:\n%s", got)
	}
}

func TestDispatchLogPrunesAndNeverFails(t *testing.T) {
	bin, _, _ := fake(t, "pi", fakePi)
	b := Binding{Name: "r", Command: bin, Tools: []string{"Read"}}
	logs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(logs, "dispatch"), 0o700); err != nil {
		t.Fatal(err)
	}
	for n := int64(1); n <= int64(config.DefaultLogsMaxFiles)+3; n++ {
		if err := os.WriteFile(logsread.DispatchPath(logs, "r", "sto_1", n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := logsread.DispatchPath(logs, "r", "sto_1", time.Now().UnixNano())
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, Request{Binding: b, Prompt: "p", Log: path}); err != nil {
		t.Fatal(err)
	}
	files, err := logsread.ListDispatch(logs)
	if err != nil || len(files) != config.DefaultLogsMaxFiles || files[0].Path != path {
		t.Fatalf("%v %d %+v", err, len(files), files)
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Runner{}.Dispatch(context.Background(), Judge, Request{Binding: b, Prompt: "p", Log: filepath.Join(blocked, "dispatch", "x.log")})
	if err != nil || res.Text != "final" {
		t.Fatalf("unwritable log failed the dispatch: %v %+v", err, res)
	}
}

func TestDispatchCarriesWorkerRole(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "worker")
	bin, _, _ := fake(t, "claude", "cat >/dev/null\nprintf '%s' \"$"+config.WorkerEnv+"\" > "+seen+"\necho '{\"result\":\"done\"}'\n")
	dispatch := func(role Role, tools ...string) string {
		t.Helper()
		b := Binding{Name: "w", Command: bin, Model: "m9", Tools: tools}
		if _, err := (Runner{}).Dispatch(context.Background(), role, Request{Binding: b, Prompt: "p"}); err != nil {
			t.Fatal(err)
		}
		return read(t, seen)
	}
	if got := dispatch(Perform, "Read", "Bash"); got != "performer" {
		t.Fatalf("performer saw %q", got)
	}
	if got := dispatch(Judge, "Read"); got != "judge" {
		t.Fatalf("judge saw %q", got)
	}
	t.Setenv(config.WorkerEnv, "judge")
	if got := dispatch(Perform, "Read", "Bash"); got != "performer" {
		t.Fatalf("performer under an inherited judge value saw %q", got)
	}
}
