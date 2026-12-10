package pi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

const (
	guardFile        = "satelle-pi-guard.ts"
	guardPlaceholder = guardFile
	guardBinaryName  = "satelle"
)

//go:embed pi_guard.ts.tmpl
var guardTemplate string

func Guard(bin string, rules []string) []byte {
	args := []string{"hook", common.VerbDeny, "--harness", Name}
	for _, r := range rules {
		args = append(args, "--rule", r)
	}
	quoted, _ := json.Marshal(bin)
	list, _ := json.Marshal(args)
	return []byte(strings.NewReplacer("__SATELLE_BIN__", string(quoted), "__SATELLE_ARGS__", string(list)).Replace(guardTemplate))
}

var executable = os.Executable

func guardBinary() (string, error) {
	exe, err := executable()
	if err != nil {
		return "", fmt.Errorf("pi guard: cannot locate the dispatching binary: %w", err)
	}
	ext := filepath.Ext(exe)
	if !strings.EqualFold(ext, ".exe") {
		ext = ""
	}
	if strings.TrimSuffix(filepath.Base(exe), ext) == guardBinaryName {
		return exe, nil
	}
	sibling := filepath.Join(filepath.Dir(exe), guardBinaryName+ext)
	if fi, err := os.Stat(sibling); err == nil && fi.Mode().IsRegular() && (ext != "" || fi.Mode().Perm()&0o111 != 0) {
		return sibling, nil
	}
	return "", fmt.Errorf("pi guard: the dispatching binary %s is not satelle and no satelle sits beside it", exe)
}
