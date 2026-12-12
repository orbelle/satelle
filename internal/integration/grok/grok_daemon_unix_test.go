//go:build !windows

package grok

import (
	"context"
	"strings"
	"testing"
	"time"
)

func daemonShim(t *testing.T, msg string) (bin, dir string) {
	t.Helper()
	return startShim(t, func(string) string { return "cat >&2 <<'MSG'\n" + msg + "\nMSG\nexit 1\n" })
}

func TestRunNamesTheDaemonNotStarting(t *testing.T) {
	shortPolicyWait(t, time.Millisecond, 5*time.Millisecond)
	for _, tc := range []struct {
		name, stderr, log string
	}{
		{"new daemon", "grok: the new daemon did not start (log: /tmp/x/daemon-42-ab.log)", "/tmp/x/daemon-42-ab.log"},
		{"process not started", "grok: could not start the Grok process managing the background service. Its log is /tmp/x/daemon-42-ab.log.", "/tmp/x/daemon-42-ab.log"},
		{"did not listen", "grok: the Grok process managing the background service did not listen at /run/grok.sock", daemonLogDir},
		{"exited", "grok: Grok's background service exited: see /tmp/u/.grok/agent-host/daemon-logs/daemon-42-ab.log", "/tmp/u/.grok/agent-host/daemon-logs/daemon-42-ab.log"},
		{"still waiting", "grok: still waiting for Grok's background service to start (30s)", daemonLogDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, dir := daemonShim(t, tc.stderr)
			_, err := Dispatch{}.Run(context.Background(), shimReq(bin, t))
			if err == nil {
				t.Fatal("want an error")
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, daemonNotStarted) || !strings.Contains(msg, tc.log) || !strings.Contains(msg, "exit status 1") {
				t.Fatalf("err %q", msg)
			}
			if n := startCount(t, dir); n != 1 {
				t.Fatalf("starts %d, want 1 (a daemon failure is not retried)", n)
			}
		})
	}
}

func TestRunNamesTheDaemonFromStdout(t *testing.T) {
	bin, _ := startShim(t, func(string) string {
		return "echo 'grok: the new daemon did not start (log: /tmp/x/daemon-5-cd.log)'\nexit 1\n"
	})
	_, err := Dispatch{}.Run(context.Background(), shimReq(bin, t))
	if err == nil || !strings.HasPrefix(err.Error(), daemonNotStarted) || !strings.Contains(err.Error(), "/tmp/x/daemon-5-cd.log") {
		t.Fatalf("err %v", err)
	}
}

func TestRunLeavesOtherFailuresAlone(t *testing.T) {
	bin, _ := failingShim(t, "Error: not signed in")
	_, err := Dispatch{}.Run(context.Background(), shimReq(bin, t))
	if err == nil || strings.Contains(err.Error(), daemonNotStarted) {
		t.Fatalf("err %v", err)
	}
}
