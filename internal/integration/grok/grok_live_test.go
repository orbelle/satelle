//go:build !windows

package grok_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/integration/common"
	"github.com/bobmcallan/satelle/internal/integration/grok"
)

var verdictLine = regexp.MustCompile(`VERDICT: (accept|reject)`)

func TestGrokJudgeStartsWithAndWithoutSandboxEnv(t *testing.T) {
	if os.Getenv("SATELLE_LIVE_GROK") != "1" {
		t.Skip("set SATELLE_LIVE_GROK=1 to run grok live")
	}
	if _, err := exec.LookPath("grok"); err != nil {
		t.Skip("grok is not on PATH")
	}
	model := os.Getenv("SATELLE_LIVE_GROK_MODEL")
	if model == "" {
		model = "grok-4.7"
	}
	wt := t.TempDir()
	gittest.Git(t, wt, "init", "-q")
	nonce := fmt.Sprintf("nonce-%d", rand.Int64())
	hello := filepath.Join(wt, "hello.txt")
	if err := os.WriteFile(hello, []byte(nonce+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	base, secrets := config.TargetAgentEnv(os.Environ(), grok.Dispatch{}.Confinement().AuthEnv, nil)
	base = slices.DeleteFunc(base, func(kv string) bool {
		return strings.HasPrefix(kv, "GROK_SANDBOX=") || strings.HasPrefix(kv, "__GROK_INSIDE_BWRAP=")
	})
	b := common.Binding{Name: "live-judge", Command: "grok", Model: model, Tools: []string{"Read", "Grep", "Glob"}}
	for _, tc := range []struct {
		name  string
		extra []string
	}{
		{"worker-session", []string{"GROK_SANDBOX=workspace", "__GROK_INSIDE_BWRAP=1"}},
		{"unsandboxed-session", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			environ := append(slices.Clone(base), tc.extra...)
			trace := common.OpenLog(filepath.Join(t.TempDir(), "judge.log"))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			res, err := grok.Dispatch{}.Run(ctx, common.Request{
				Binding: b,
				Dir:     scratch,
				Trace:   trace,
				Redact:  common.ValueRedactor(secrets),
				Target:  &common.Target{Repo: "live", Worktree: wt, Scratch: scratch, Confined: true, Environ: environ},
				Prompt: "You are a read-only reviewer. Read the file " + hello + " by its absolute path and quote its contents. " +
					"Then end your answer with one line that is exactly `VERDICT: accept` or `VERDICT: reject`.",
			})
			trace.Close()
			if err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			if ctx.Err() != nil {
				t.Fatal("the run hung until the timeout")
			}
			if !strings.Contains(res.Text, nonce) {
				t.Errorf("the judge did not read hello.txt: %s", res.Text)
			}
			if !verdictLine.MatchString(res.Text) {
				t.Errorf("the judge returned no verdict: %s", res.Text)
			}
			if got := strings.TrimSpace(gittest.Git(t, wt, "status", "--porcelain")); got != "?? hello.txt" {
				t.Errorf("git status after the run:\n%s", got)
			}
			t.Logf("%s judge answered (%d in, %d out, model %s): %s", tc.name, res.TokensIn, res.TokensOut, res.Model, res.Text)
		})
	}
}
