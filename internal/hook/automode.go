package hook

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/integration"
	"github.com/bobmcallan/satelle/internal/integration/common"
)

var ErrAutoModeUnavailable = common.ErrAutoModeUnavailable

func AutoModeLines(guidance []byte) []string { return common.AutoModeLines(guidance) }

func autoModeAdapter(harness string) (common.HookAdapter, error) {
	a, ok := integration.Hook(harness)
	if !ok {
		return nil, fmt.Errorf("unknown harness %q (one of %s)", harness, strings.Join(Harnesses, ", "))
	}
	return a, nil
}

func AutoModeDisplay(harness string) (string, error) {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return "", err
	}
	return a.AutoModeDisplay()
}

type AutoModeRules = common.AutoModeRules
type AutoModeSource = common.AutoModeSource

func AutoModeSourceOf(harness string) (AutoModeSource, error) {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return AutoModeSource{}, err
	}
	return a.AutoModeSource()
}

func ParseAutoMode(harness string, body []byte) (AutoModeRules, error) {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return AutoModeRules{}, err
	}
	return a.ParseAutoMode(body)
}

func FormatAutoMode(harness string, r AutoModeRules) ([]byte, error) {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return nil, err
	}
	return a.FormatAutoMode(r)
}

type AssessInput = common.AssessInput
type Assessment = common.Assessment
type Sourced = common.Sourced
type SourcedBody = common.SourcedBody

func AssessAvailable(harness string) error {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return err
	}
	if _, err := a.AssessAutoMode(AssessInput{}); errors.Is(err, common.ErrAssessUnavailable) {
		return err
	}
	return nil
}

func AssessAutoMode(harness string, in AssessInput) (Assessment, error) {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return Assessment{}, err
	}
	return a.AssessAutoMode(in)
}

type InstallResult struct {
	Path          string
	Changed       bool
	NoSettingsDir bool
	Added         []string
	Removed       []string
}

func InstallAutoMode(harness string, r AutoModeRules) (InstallResult, error) {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return InstallResult{}, err
	}
	display, err := a.AutoModeDisplay()
	if err != nil {
		return InstallResult{}, err
	}
	rel, ok := strings.CutPrefix(display, "~/")
	if !ok {
		return InstallResult{}, fmt.Errorf("%s: auto-mode settings path %q is not under the home directory", harness, display)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return InstallResult{}, err
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return InstallResult{}, err
	}
	path := filepath.Join(home, filepath.FromSlash(rel))
	dir := filepath.Dir(path)
	res := InstallResult{Path: path}
	if missing, err := realDirsBelow(home, filepath.Dir(rel)); err != nil || missing {
		res.NoSettingsDir = missing
		return res, err
	}
	in, err := gitfacts.InWorkTree(dir)
	if err != nil {
		return res, err
	}
	if in {
		return res, fmt.Errorf("%s lies inside a git working tree; satelle writes auto-mode guidance only to user settings outside any repository", path)
	}
	var prev []byte
	mode := os.FileMode(0o644)
	finfo, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return res, err
	case !finfo.Mode().IsRegular():
		return res, fmt.Errorf("%s is a symlink or not a regular file; satelle writes auto-mode guidance only to a regular file", path)
	default:
		mode = finfo.Mode().Perm()
		if prev, err = os.ReadFile(path); err != nil {
			return res, err
		}
	}
	m, err := a.MergeAutoMode(prev, r)
	if err != nil {
		return res, fmt.Errorf("%s: %w", path, err)
	}
	if !m.Changed {
		return res, nil
	}
	if err := replaceFile(path, m.Body, mode); err != nil {
		return res, err
	}
	res.Changed, res.Added, res.Removed = true, m.Added, m.Removed
	return res, nil
}

func realDirsBelow(home, relDir string) (missing bool, err error) {
	prefix := home
	for _, part := range strings.Split(filepath.ToSlash(relDir), "/") {
		prefix = filepath.Join(prefix, part)
		info, err := os.Lstat(prefix)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return true, nil
		case err != nil:
			return false, err
		case !info.IsDir():
			return false, fmt.Errorf("%s is a symlink or not a directory; satelle writes auto-mode guidance only below real directories under ~ (~/%s)", prefix, filepath.ToSlash(relDir))
		}
	}
	return false, nil
}

func AutoModeHarnesses(names []string) []string {
	var out []string
	for _, h := range names {
		if _, err := AutoModeDisplay(h); err == nil {
			out = append(out, h)
		}
	}
	return out
}

func replaceFile(path string, body []byte, mode os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if err = tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err = tmp.Write(body); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	d, derr := os.Open(dir)
	if derr != nil {
		return nil
	}
	defer d.Close()
	_ = d.Sync()
	return nil
}
