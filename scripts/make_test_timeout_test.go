//go:build !windows

package scripts_test

import (
	"os/exec"
	"strings"
	"testing"
)

func makeTestLine(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Fatal("make is required and is not on PATH")
	}
	cmd := exec.Command("make", append([]string{"-n", "-C", "..", "test"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n test %v: %v\n%s", args, err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "go test ") {
			return line
		}
	}
	t.Fatalf("make -n test %v prints no go test line:\n%s", args, out)
	return ""
}

func TestMakeTestGivesGoTestAnExplicitTimeout(t *testing.T) {
	if line := makeTestLine(t); !strings.Contains(line, "-timeout 30m ") {
		t.Errorf("make test: %q, want -timeout 30m", line)
	}
	if line := makeTestLine(t, "TESTTIMEOUT=45m"); !strings.Contains(line, "-timeout 45m ") || strings.Contains(line, "-timeout 30m") {
		t.Errorf("make test TESTTIMEOUT=45m: %q, want -timeout 45m only", line)
	}
	if line := makeTestLine(t, "STRICT=1"); !strings.Contains(line, "-count=3 -shuffle=on -timeout 30m") {
		t.Errorf("make test STRICT=1: %q, want STRICTFLAGS' -timeout 30m", line)
	}
}
