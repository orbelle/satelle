package gitfacts

import (
	"os"
	"path/filepath"
	"strings"
)

func GitdirLine(path, base, prefix string) (string, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	line, ok := strings.CutPrefix(strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), prefix)
	if !ok || line == "" || strings.ContainsAny(line, "\r\n") {
		return "", false
	}
	if !filepath.IsAbs(line) {
		line = filepath.Join(base, line)
	}
	return filepath.Clean(line), true
}

func canonDir(p string) (string, bool) {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	return filepath.Clean(r), true
}

func realDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

func LinkedCommonDir(tree string) (string, bool) {
	g, ok := GitdirLine(filepath.Join(tree, ".git"), tree, "gitdir: ")
	if !ok || !realDir(g) {
		return "", false
	}
	if g, ok = canonDir(g); !ok {
		return "", false
	}
	c, ok := GitdirLine(filepath.Join(g, "commondir"), g, "")
	if !ok {
		return "", false
	}
	common, ok := canonDir(c)
	if !ok || !realDir(common) {
		return "", false
	}
	if filepath.Dir(g) != filepath.Join(common, "worktrees") {
		return "", false
	}
	back, ok := GitdirLine(filepath.Join(g, "gitdir"), g, "")
	if !ok {
		return "", false
	}
	if b, ok := canonDir(back); !ok || b != filepath.Join(tree, ".git") {
		return "", false
	}
	return common, true
}
