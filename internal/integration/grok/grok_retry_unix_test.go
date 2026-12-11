//go:build !windows

package grok

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

const policyRaceMsg = "Error: grok managed policy is being updated by another grok process"

func startShim(t *testing.T, body func(dir string) string) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "grok")
	script := "#!/bin/sh\necho start >> " + filepath.Join(dir, "starts") + "\n" + body(dir)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, dir
}

func failingShim(t *testing.T, stderr string) (bin, dir string) {
	t.Helper()
	return startShim(t, func(string) string { return "echo '" + stderr + "' >&2\nexit 1\n" })
}

func policyRaceShim(t *testing.T) (bin, dir string) {
	t.Helper()
	return startShim(t, func(dir string) string {
		return "if mkdir " + filepath.Join(dir, "first") + " 2>/dev/null; then\n  echo '" + policyRaceMsg + "' >&2\n  exit 1\nfi\nprintf '{\"text\":\"ok\"}'\n"
	})
}

func shortPolicyWait(t *testing.T, min, max time.Duration) {
	t.Helper()
	oldMin, oldMax := policyWaitMin, policyWaitMax
	policyWaitMin, policyWaitMax = min, max
	t.Cleanup(func() { policyWaitMin, policyWaitMax = oldMin, oldMax })
}

func shimReq(bin string, t *testing.T) common.Request {
	return common.Request{
		Binding: common.Binding{Name: "r", Command: bin, Tools: []string{"Read", "Grep", "Glob"}},
		Prompt:  "p",
		Dir:     t.TempDir(),
	}
}

func startCount(t *testing.T, dir string) int {
	t.Helper()
	return len(shimLines(t, dir, "starts"))
}

func TestRunRetriesPolicyRace(t *testing.T) {
	shortPolicyWait(t, time.Millisecond, 5*time.Millisecond)
	bin, dir := policyRaceShim(t)
	var (
		wg   sync.WaitGroup
		gate = make(chan struct{})
		res  [2]common.Result
		errs [2]error
	)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			res[i], errs[i] = Dispatch{}.Run(context.Background(), shimReq(bin, t))
		}()
	}
	close(gate)
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil || res[i].Text != "ok" {
			t.Fatalf("dispatch %d: %+v %v", i, res[i], errs[i])
		}
	}
	if n := startCount(t, dir); n != 3 {
		t.Fatalf("starts %d, want 3 (one race, its retry, the other dispatch)", n)
	}
}

func TestRunPolicyRaceGivesUpAfterThreeRetries(t *testing.T) {
	shortPolicyWait(t, time.Millisecond, 5*time.Millisecond)
	bin, dir := failingShim(t, policyRaceMsg)
	_, err := Dispatch{}.Run(context.Background(), shimReq(bin, t))
	if err == nil || !strings.Contains(err.Error(), "managed policy is being updated") {
		t.Fatalf("err %v", err)
	}
	if n := startCount(t, dir); n != 4 {
		t.Fatalf("starts %d, want 4 (1 + 3 retries)", n)
	}
}

func TestRunPolicyRaceWaitHonoursCancel(t *testing.T) {
	shortPolicyWait(t, 10*time.Second, 10*time.Second+time.Millisecond)
	bin, dir := failingShim(t, policyRaceMsg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			if b, err := os.ReadFile(filepath.Join(dir, "starts")); err == nil && len(b) > 0 {
				time.Sleep(50 * time.Millisecond)
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	began := time.Now()
	_, err := Dispatch{}.Run(ctx, shimReq(bin, t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(began); d > 2*time.Second {
		t.Fatalf("run took %s after cancel", d)
	}
	if n := startCount(t, dir); n != 1 {
		t.Fatalf("starts %d, want 1", n)
	}
}

func TestRunDoesNotRetryOtherStartErrors(t *testing.T) {
	shortPolicyWait(t, time.Millisecond, 5*time.Millisecond)
	bin, dir := failingShim(t, "Error: not signed in")
	_, err := Dispatch{}.Run(context.Background(), shimReq(bin, t))
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, bin+": ") || !strings.Contains(msg, "exit status 1") || !strings.Contains(msg, "not signed in") {
		t.Fatalf("err %q", msg)
	}
	if n := startCount(t, dir); n != 1 {
		t.Fatalf("starts %d, want 1", n)
	}
}

func TestIsPolicyRace(t *testing.T) {
	race := errors.New("grok: exit status 1: " + policyRaceMsg)
	for _, tc := range []struct {
		name string
		out  string
		err  error
		want bool
	}{
		{"in error", "", race, true},
		{"in stdout only", strings.ToUpper(policyRaceMsg), errors.New("grok: exit status 1: "), true},
		{"no error", policyRaceMsg, nil, false},
		{"other error", "", errors.New("grok: exit status 1: not signed in"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPolicyRace([]byte(tc.out), tc.err); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
