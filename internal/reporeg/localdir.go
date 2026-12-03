package reporeg

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
)

var pins struct {
	mu     sync.Mutex
	common map[string]string
}

func pinKey(dataDir string) string {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(abs)
}

func Pin(dataDir, common string) {
	pins.mu.Lock()
	defer pins.mu.Unlock()
	if pins.common == nil {
		pins.common = map[string]string{}
	}
	pins.common[pinKey(dataDir)] = common
}

func pinned(dataDir string) (string, bool) {
	pins.mu.Lock()
	defer pins.mu.Unlock()
	c, ok := pins.common[pinKey(dataDir)]
	return c, ok
}

func realDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

func LocalDir(dataDir string) string {
	if filepath.Base(filepath.Clean(dataDir)) != config.DefaultDataDir || !realDir(dataDir) {
		return dataDir
	}
	want, ok := pinned(dataDir)
	if !ok || want == "" {
		return dataDir
	}
	tree, err := filepath.EvalSymlinks(filepath.Dir(pinKey(dataDir)))
	if err != nil {
		return dataDir
	}
	tree = filepath.Clean(tree)
	common, ok := gitfacts.LinkedCommonDir(tree)
	if !ok || common != want {
		return dataDir
	}
	main := config.MainCheckoutRoot(tree, common)
	if main == tree {
		return dataDir
	}
	gitDir := filepath.Join(main, ".git")
	if !realDir(gitDir) {
		return dataDir
	}
	if c, err := filepath.EvalSymlinks(gitDir); err != nil || filepath.Clean(c) != common {
		return dataDir
	}
	shared := filepath.Join(main, config.DefaultDataDir)
	if !realDir(shared) {
		return dataDir
	}
	return shared
}

func LocalFilePath(dataDir string) string {
	return filepath.Join(LocalDir(dataDir), LocalFile)
}
