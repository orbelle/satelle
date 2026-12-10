//go:build !windows

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProbeDispatchesReadOnlyInATemporaryDirectory(t *testing.T) {
	bin, argvFile, stdinFile := fake(t, "claude", "cat > STDIN\npwd > PWD\necho '{\"result\":\"ok\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}'\n")
	pwdFile := filepath.Join(filepath.Dir(bin), "pwd")
	script := strings.Replace(strings.Replace(read(t, bin), "STDIN", stdinFile, 1), "PWD", pwdFile, 1)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	b := Binding{Name: "coder", Command: bin, Tools: []string{"Read", "Edit", "Write", "Bash"}}
	res, err := Probe(context.Background(), b, 10*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "ok" {
		t.Fatalf("result %+v", res)
	}
	argv := read(t, argvFile)
	if !strings.Contains(argv, "Read,Grep,Glob") || strings.Contains(argv, "Edit") || strings.Contains(argv, "Write,") || strings.Contains(argv, "\nBash\n") {
		t.Fatalf("probe grant is not read-only:\n%s", argv)
	}
	if in := read(t, stdinFile); !strings.HasPrefix(in, ProbePrompt) || !strings.Contains(in, "is an empty scratch folder") {
		t.Fatalf("stdin %q, want the probe prompt confined as a target dispatch", in)
	}
	wd := strings.TrimSpace(read(t, pwdFile))
	if !strings.Contains(filepath.Base(wd), "satelle-probe-") {
		t.Fatalf("probe ran in %s", wd)
	}
	if _, err := os.Stat(wd); !os.IsNotExist(err) {
		t.Fatalf("probe directory %s left behind", wd)
	}
}

func TestProbeKeepsCodemode(t *testing.T) {
	bin, argvFile, _ := fake(t, "pi", recordPiEnv+fakePi)
	envFile := filepath.Join(filepath.Dir(bin), "env")
	if _, err := Probe(context.Background(), Binding{Name: "j", Command: bin, Tools: []string{"Read", "Grep", "Glob", "Codemode"}}, 10*time.Second, nil); err != nil {
		t.Fatal(err)
	}
	argv := read(t, argvFile)
	if !strings.Contains(argv, "--tools\nread,grep,find,ls,codemode\n") || !strings.Contains(argv, "--extension\nbuiltin:codemode\n") {
		t.Fatalf("a codemode judge's probe argv:\n%s", argv)
	}
	if dir := recordedEnv(t, envFile)["TMPDIR"]; !strings.HasPrefix(filepath.Base(dir), "satelle-pi-codemode-") {
		t.Fatalf("probe TMPDIR %q, want a per-run codemode dir", dir)
	}
	if _, err := Probe(context.Background(), Binding{Name: "c", Command: bin, Tools: []string{"Read", "Edit", "Write", "Bash", "Codemode"}}, 10*time.Second, nil); err != nil {
		t.Fatal(err)
	}
	argv = read(t, argvFile)
	if !strings.Contains(argv, "--tools\nread,grep,find,ls,codemode\n") || strings.Contains(argv, "satelle-pi-guard") || strings.Count(argv, "--extension\n") != 1 {
		t.Fatalf("a codemode performer's probe argv:\n%s", argv)
	}
}

func TestProbeRefusesABlankAnswerAndAFailure(t *testing.T) {
	blank, _, _ := fake(t, "claude", "echo '{\"result\":\"  \"}'\n")
	if _, err := Probe(context.Background(), Binding{Name: "b", Command: blank, Tools: []string{"Read"}}, 10*time.Second, nil); err == nil || !strings.Contains(err.Error(), "answered with nothing") {
		t.Fatalf("blank answer: %v", err)
	}
	fail, _, _ := fake(t, "claude", "echo 'Not logged in' >&2\nexit 1\n")
	if _, err := Probe(context.Background(), Binding{Name: "b", Command: fail, Tools: []string{"Read"}}, 10*time.Second, nil); err == nil || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("failure: %v", err)
	}
	hang, _, _ := fake(t, "claude", "sleep 5\n")
	start := time.Now()
	if _, err := Probe(context.Background(), Binding{Name: "b", Command: hang, Tools: []string{"Read"}}, 200*time.Millisecond, nil); err == nil {
		t.Fatal("a hung agent answered")
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("probe took %s past its timeout", d)
	}
}

func TestProbeRunsInTheDispatchEnvironment(t *testing.T) {
	bin, _, _ := fake(t, "claude", "env > ENV\ncat >/dev/null\necho '{\"result\":\"ok\"}'\n")
	envFile := filepath.Join(filepath.Dir(bin), "env")
	if err := os.WriteFile(bin, []byte(strings.Replace(read(t, bin), "ENV", envFile, 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROBE_SIGNIN", "x")
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-key-value")
	t.Setenv("PLAIN_EXTRA", "x")
	b := Binding{Name: "b", Command: bin, Tools: []string{"Read"}}
	if _, err := Probe(context.Background(), b, 10*time.Second, []string{"PLAIN_EXTRA"}); err != nil {
		t.Fatal(err)
	}
	env := "\n" + read(t, envFile)
	for _, w := range []string{"\nANTHROPIC_API_KEY=", "\nPLAIN_EXTRA="} {
		if !strings.Contains(env, w) {
			t.Errorf("the dispatched probe lacks %s:\n%s", w[1:], env)
		}
	}
	if strings.Contains(env, "\nPROBE_SIGNIN=") {
		t.Errorf("the dispatched probe received PROBE_SIGNIN, which the dispatch allowlist drops:\n%s", env)
	}
	if _, err := ProbeShell(context.Background(), b, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if env := "\n" + read(t, envFile); !strings.Contains(env, "\nPROBE_SIGNIN=") {
		t.Errorf("the shell probe lacks PROBE_SIGNIN:\n%s", env)
	}
}
