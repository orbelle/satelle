package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

func FormatAutoMode(harness string, guidance []byte) ([]byte, error) {
	a, err := autoModeAdapter(harness)
	if err != nil {
		return nil, err
	}
	return a.FormatAutoMode(guidance)
}

type InstallResult struct {
	Path     string
	Changed  bool
	NoClaude bool
	Added    []string
	Removed  []string
}

func InstallAutoMode(harness string, lines []string) (InstallResult, error) {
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
	dinfo, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		res.NoClaude = true
		return res, nil
	case err != nil:
		return res, err
	case !dinfo.IsDir():
		return res, fmt.Errorf("%s is a symlink or not a directory; satelle writes auto-mode guidance only to a real ~/%s", dir, filepath.ToSlash(filepath.Dir(rel)))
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
	body, changed, err := a.MergeAutoMode(prev, lines)
	if err != nil {
		return res, fmt.Errorf("%s: %w", path, err)
	}
	if !changed {
		return res, nil
	}
	oldLines := settingsEnvironment(prev)
	newLines := settingsEnvironment(body)
	res.Added = missingFrom(newLines, oldLines)
	res.Removed = missingFrom(oldLines, newLines)
	if err := replaceFile(path, body, mode); err != nil {
		return res, err
	}
	res.Changed = true
	return res, nil
}

func settingsEnvironment(settings []byte) []string {
	var doc struct {
		AutoMode struct {
			Environment []string `json:"environment"`
		} `json:"autoMode"`
	}
	if json.Unmarshal(settings, &doc) != nil {
		return nil
	}
	return slices.DeleteFunc(doc.AutoMode.Environment, func(s string) bool { return s == "$defaults" })
}

func missingFrom(lines, other []string) []string {
	var out []string
	for _, l := range lines {
		if !slices.Contains(other, l) {
			out = append(out, l)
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
