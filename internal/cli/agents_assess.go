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

func assessInput(r repo, src hook.AutoModeSource) (hook.AssessInput, error) {
	var in hook.AssessInput
	reposTOML, err := reporeg.ReadRegular(filepath.Join(r.DataDir, kernel.ReposFile))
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
		cmds, err := rootCommands(r.DataDir, root, defined)
		if err != nil {
			return in, err
		}
		in.Commands = append(in.Commands, cmds...)
	}
	in.Commands = slices.DeleteFunc(in.Commands, func(c hook.Sourced) bool { return defined[c.Value] })
	if in.Paths, err = partPaths(r.DataDir, parts); err != nil {
		return in, err
	}
	rel := autoModeRel(src)
	body, err := reporeg.ReadRegular(filepath.Join(r.DataDir, src.File))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return in, fmt.Errorf("%s: %w", rel, err)
	default:
		in.Existing = append(in.Existing, hook.SourcedBody{Rel: rel, Body: body})
	}
	if src.Parts {
		copies, err := kernel.PartFiles(r.DataDir, src.File)
		if err != nil {
			return in, err
		}
		for _, c := range copies {
			in.Existing = append(in.Existing, hook.SourcedBody{Rel: c.Rel, Body: c.Body})
		}
	}
	return in, nil
}

func rootCommands(dataDir, root string, defined map[string]bool) ([]hook.Sourced, error) {
	var out []hook.Sourced
	scan := func(rel string, extract func(string) []workflow.Command) error {
		body, err := reporeg.ReadRegular(filepath.Join(dataDir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("%s/%s: %w", config.DefaultDataDir, rel, err)
		}
		for _, c := range extract(string(body)) {
			out = append(out, hook.Sourced{Value: c.Name, Source: fmt.Sprintf("%s/%s:%d", config.DefaultDataDir, rel, c.Line)})
		}
		return nil
	}
	wfDir := path.Join(root, kernel.WorkflowsDir)
	ents, err := os.ReadDir(filepath.Join(dataDir, filepath.FromSlash(wfDir)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s/%s: cannot be read", config.DefaultDataDir, wfDir)
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	for _, e := range ents {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		if err := scan(path.Join(wfDir, e.Name()), workflow.BlockCommands); err != nil {
			return nil, err
		}
	}
	skillsDir := path.Join(root, kernel.SkillsDir)
	base := filepath.Join(dataDir, filepath.FromSlash(skillsDir))
	if info, err := os.Lstat(base); err != nil || !info.IsDir() {
		return out, nil
	}
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != base && d.Name() == "testdata" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		sub, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		rel := path.Join(skillsDir, filepath.ToSlash(sub))
		switch path.Ext(rel) {
		case ".sh":
			return scan(rel, func(text string) []workflow.Command {
				for _, f := range workflow.ScriptFunctions(text) {
					defined[f] = true
				}
				return workflow.ScriptCommands(text)
			})
		case ".md":
			return scan(rel, workflow.BlockCommands)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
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
