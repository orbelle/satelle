package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type assessFiles interface {
	read(rel string) ([]byte, error)
	files(dir string) ([]string, error)
}

var errNotDir = errors.New("not a directory")

type workFiles struct{ dataDir string }

func (w workFiles) read(rel string) ([]byte, error) {
	return reporeg.ReadRegular(filepath.Join(w.dataDir, filepath.FromSlash(rel)))
}

func (w workFiles) files(dir string) ([]string, error) {
	base := filepath.Join(w.dataDir, filepath.FromSlash(dir))
	info, err := os.Lstat(base)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case !info.IsDir():
		return nil, errNotDir
	}
	var out []string
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		sub, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		out = append(out, path.Join(dir, filepath.ToSlash(sub)))
		return nil
	})
	sort.Strings(out)
	return out, err
}

type committedFiles struct{ tree kernel.CommittedTree }

func (c committedFiles) read(rel string) ([]byte, error) {
	body, found, err := c.tree.Read(path.Join(config.DefaultDataDir, rel))
	switch {
	case err != nil:
		return nil, err
	case !found:
		return nil, os.ErrNotExist
	}
	return body, nil
}

func (c committedFiles) files(dir string) ([]string, error) {
	full := path.Join(config.DefaultDataDir, dir)
	if !c.tree.IsDir(full) {
		if _, found, err := c.tree.Read(full); found || err != nil {
			return nil, errNotDir
		}
		return nil, nil
	}
	var out []string
	for _, p := range c.tree.Files(full) {
		out = append(out, strings.TrimPrefix(p, config.DefaultDataDir+"/"))
	}
	return out, nil
}

func assessInput(r repo, src hook.AutoModeSource, files assessFiles) (hook.AssessInput, error) {
	var in hook.AssessInput
	reposTOML, err := files.read(kernel.ReposFile)
	switch {
	case errors.Is(err, os.ErrNotExist):
		reposTOML = nil
	case err != nil:
		return in, fmt.Errorf("%s/%s: %w", config.DefaultDataDir, kernel.ReposFile, err)
	}
	parts, err := kernel.RegisteredParts(reposTOML)
	if err != nil {
		return in, err
	}
	roots := []string{""}
	for _, x := range parts {
		roots = append(roots, path.Join(kernel.PartsDir, x))
	}
	defined := map[string]bool{}
	for _, root := range roots {
		cmds, err := rootCommands(files, root, defined)
		if err != nil {
			return in, err
		}
		in.Commands = append(in.Commands, cmds...)
	}
	in.Commands = slices.DeleteFunc(in.Commands, func(c hook.Sourced) bool { return defined[c.Value] })
	if w, ok := files.(workFiles); ok {
		if in.Paths, err = partPaths(w.dataDir, parts); err != nil {
			return in, err
		}
	}
	existing := []hook.SourcedBody{{Rel: autoModeRel(src)}}
	if src.Parts {
		for _, x := range parts {
			existing = append(existing, hook.SourcedBody{Rel: path.Join(config.DefaultDataDir, kernel.PartsDir, x, src.File)})
		}
	}
	for _, e := range existing {
		body, err := files.read(strings.TrimPrefix(e.Rel, config.DefaultDataDir+"/"))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return in, fmt.Errorf("%s: %w", e.Rel, err)
		default:
			in.Existing = append(in.Existing, hook.SourcedBody{Rel: e.Rel, Body: body})
		}
	}
	return in, nil
}

func rootCommands(files assessFiles, root string, defined map[string]bool) ([]hook.Sourced, error) {
	var out []hook.Sourced
	scan := func(rel string, extract func(string) []workflow.Command) error {
		body, err := files.read(rel)
		if err != nil {
			return fmt.Errorf("%s/%s: %w", config.DefaultDataDir, rel, err)
		}
		for _, c := range extract(string(body)) {
			out = append(out, hook.Sourced{Value: c.Name, Source: fmt.Sprintf("%s/%s:%d", config.DefaultDataDir, rel, c.Line)})
		}
		return nil
	}
	wfDir := path.Join(root, kernel.WorkflowsDir)
	wfs, err := files.files(wfDir)
	if err != nil {
		return nil, fmt.Errorf("%s/%s: cannot be read", config.DefaultDataDir, wfDir)
	}
	for _, rel := range wfs {
		if path.Dir(rel) != wfDir || !strings.HasSuffix(rel, ".toml") {
			continue
		}
		if err := scan(rel, workflow.BlockCommands); err != nil {
			return nil, err
		}
	}
	skillsDir := path.Join(root, kernel.SkillsDir)
	skills, err := files.files(skillsDir)
	switch {
	case errors.Is(err, errNotDir):
		return out, nil
	case err != nil:
		return nil, err
	}
	for _, rel := range skills {
		if slices.Contains(strings.Split(path.Dir(strings.TrimPrefix(rel, skillsDir+"/")), "/"), "testdata") {
			continue
		}
		var err error
		switch path.Ext(rel) {
		case ".sh":
			err = scan(rel, func(text string) []workflow.Command {
				for _, f := range workflow.ScriptFunctions(text) {
					defined[f] = true
				}
				return workflow.ScriptCommands(text)
			})
		case ".md":
			err = scan(rel, workflow.BlockCommands)
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func committedAssessment(r repo, harness string, src hook.AutoModeSource, ref string) (committed, derived hook.AutoModeRules, body []byte, found bool, err error) {
	tree, found, err := kernel.OpenCommittedTree(r.Tree, ref, config.DefaultDataDir)
	if err != nil || !found {
		return committed, derived, nil, false, err
	}
	files := committedFiles{tree}
	body, err = files.read(src.File)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return committed, derived, nil, false, nil
	case err != nil:
		return committed, derived, nil, false, err
	}
	if committed, err = hook.ParseAutoMode(harness, body); err != nil {
		return committed, derived, nil, false, fmt.Errorf("%s: %w", autoModeRel(src), err)
	}
	in, err := assessInput(r, src, files)
	if err != nil {
		return committed, derived, nil, false, err
	}
	a, err := hook.AssessAutoMode(harness, in)
	if err != nil {
		return committed, derived, nil, false, err
	}
	all, err := hook.ParseAutoMode(harness, a.Body)
	if err != nil {
		return committed, derived, nil, false, err
	}
	derived.Lines = slices.DeleteFunc(all.Lines, func(l string) bool { return slices.Contains(committed.Lines, l) })
	return committed, derived, body, true, nil
}

func partPaths(dataDir string, parts []string) ([]hook.Sourced, error) {
	if _, err := os.Lstat(filepath.Join(dataDir, kernel.ReposLocalFile)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	fix := func(err error) error {
		msg := fmt.Sprintf("agents auto-mode assess: fix %s/%s first; satelle validate lists its problems", config.DefaultDataDir, kernel.ReposLocalFile)
		if err != nil {
			msg += ": " + err.Error()
		}
		return errors.New(msg)
	}
	reg, err := reporeg.Load(dataDir)
	if err != nil {
		return nil, fix(err)
	}
	var out []hook.Sourced
	for _, x := range parts {
		p, mapped, ok := reg.LocalPath(x)
		switch {
		case !mapped:
			continue
		case !ok:
			return nil, fix(fmt.Errorf("repos.%s is not a valid checkout mapping", x))
		}
		out = append(out, hook.Sourced{Value: p, Source: fmt.Sprintf("%s/%s [repos.%s]", config.DefaultDataDir, kernel.ReposLocalFile, x)})
	}
	return out, nil
}
