//go:build !windows

package agent

import (
	"context"
	"strings"
	"testing"
)

func TestTargetDispatchKeepsGrokDaemonCause(t *testing.T) {
	wt, scratch := targetDirs(t)
	bin, _, _ := fake(t, "grok", "echo 'grok: the new daemon did not start (log: /tmp/x/daemon-1-ab.log)' >&2\nexit 1\n")
	req := targetReq(Binding{Name: "g", Command: bin, Tools: readGrant}, wt, scratch, false)
	_, err := Runner{}.Dispatch(context.Background(), Judge, req)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, w := range []string{"its background service (the daemon, host-server) did not start", "daemon log: /tmp/x/daemon-1-ab.log"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("target dispatch error %q lacks %q", err, w)
		}
	}
}
