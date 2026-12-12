//go:build !linux && !windows

package agent

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadBoundJudgeRunsAsTodayOffLinux(t *testing.T) {
	stub, argvFile, _ := fake(t, "claude", "cat >/dev/null\necho '{\"result\":\"done\"}'\n")
	dir := t.TempDir()
	req := Request{Binding: Binding{Name: "j", Command: stub, Tools: readGrant}, Prompt: "p", Dir: dir, ReadBound: []string{dir},
		Log: filepath.Join(t.TempDir(), "trace.log")}
	res, err := Runner{}.Dispatch(context.Background(), Judge, req)
	if err != nil || res.Text != "done" || !shimRan(t, argvFile) {
		t.Fatalf("res %+v err %v", res, err)
	}
	if trace := read(t, req.Log); !strings.Contains(trace, "satelle: read bound: not applied: no mount namespace on "+runtime.GOOS) {
		t.Errorf("trace:\n%s", trace)
	}
}
