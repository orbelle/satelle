package substratetest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	relativeSubstrate = regexp.MustCompile(`"(\.\./)+\.satelle|Join\(("\.\.",\s*)+"\.satelle"|"(\.\./)+"\s*\+`)
	repoGitScan       = regexp.MustCompile(`(Command|Git)\(t, "\.\.", "(ls-files|grep)"`)
	substrateGlob     = regexp.MustCompile(`filepath\.Glob\(.*substratetest\.`)
)

func TestTestsReadTheSubstrateThroughOneRoot(t *testing.T) {
	root := ModuleRoot(t)
	var bad []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".satelle", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "internal/substratetest/") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if relativeSubstrate.MatchString(line) || repoGitScan.MatchString(line) && !strings.Contains(line, ":(exclude).satelle") {
				bad = append(bad, fmt.Sprintf("%s:%d: reads the repository's substrate by a relative path; use substratetest.Path, Root or Files", rel, i+1))
			}
			if substrateGlob.MatchString(line) {
				bad = append(bad, fmt.Sprintf("%s:%d: globs a path under the substrate root, which reads the root's own metacharacters; use substratetest.Glob", rel, i+1))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bad {
		t.Error(b)
	}
}

func TestGuardPatternsCatchARelativeRead(t *testing.T) {
	for _, line := range []string{
		`os.ReadFile("../.satelle/skills/x.md")`,
		`os.ReadFile("../../.satelle/satelle.toml")`,
		`filepath.Join("..", "..", ".satelle", "skills")`,
		`filepath.Join("..", ".satelle")`,
		`filepath.Abs("../" + releaseNodeScript)`,
	} {
		if !relativeSubstrate.MatchString(line) {
			t.Errorf("the guard misses %s", line)
		}
	}
	if !repoGitScan.MatchString(`gittest.Command(t, "..", "ls-files", "-z")`) {
		t.Error("the guard misses a repository-wide git scan")
	}
	if !substrateGlob.MatchString(`filepath.Glob(filepath.Join(substratetest.Root(t), "workflows", "*.toml"))`) {
		t.Error("the guard misses a glob under the substrate root")
	}
}
