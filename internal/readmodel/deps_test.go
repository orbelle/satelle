package readmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadModelStaysOffTheCLI(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	for _, f := range []string{"internal/cli", "internal/kernel", "internal/uipush"} {
		if strings.Contains(string(out), "github.com/bobmcallan/satelle/"+f+"\n") {
			t.Errorf("internal/readmodel must not depend on %s", f)
		}
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"os/exec"`) {
			t.Errorf("%s imports os/exec: satelled's read model never starts a satelle process", f)
		}
	}
}
