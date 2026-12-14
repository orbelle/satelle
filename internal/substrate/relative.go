package substrate

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/remotedef"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/shq"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const RelativeField = "substrate-dir"

var relativeDirs = []string{"skills", "tasks"}

func RelativeReads(dataDir string, remotes []string) ([]Finding, error) {
	base := filepath.Dir(dataDir)
	var out []Finding
	add := func(rel string, line int, words []string, env string) {
		if f, ok := relativeFinding(rel, line, words, env); ok {
			out = append(out, f)
		}
	}
	for _, d := range relativeDirs {
		root := filepath.Join(dataDir, d)
		err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) && p == root {
					return nil
				}
				return err
			}
			if e.IsDir() {
				if e.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(p)
			if ext != ".sh" && ext != ".md" {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(base, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			lines := workflow.ShellScriptLines
			if ext == ".md" {
				lines = workflow.ShellBlockLines
			}
			first, last, check := 0, 0, false
			if d == "skills" && ext == ".md" {
				if name, ok := skillFileName(root, p); ok {
					first, last, check = checkSpan(name, string(b))
				}
			}
			for _, l := range lines(string(b)) {
				env := config.SubstrateDirEnv
				if check && l.Line >= first && l.Line <= last {
					env = config.PolicyDirEnv
				}
				add(rel, l.Line, l.Words, env)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, r := range remotes {
		b, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(r)))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		rel := filepath.ToSlash(filepath.Join(filepath.Base(dataDir), filepath.FromSlash(r)))
		for _, l := range remotedef.SetupLines(b) {
			add(rel, l.Line, workflow.ShellWords(l.Command), config.SubstrateDirEnv)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

func RelativePath(word string) (string, string, bool) {
	w := strings.TrimLeft(word, "<>")
	if f := strings.Fields(w); len(f) > 0 {
		w = f[0]
	}
	rest, ok := strings.CutPrefix(w, "./"+config.DefaultDataDir+"/")
	if !ok {
		rest, ok = strings.CutPrefix(w, config.DefaultDataDir+"/")
	}
	if !ok {
		return "", "", false
	}
	return w, rest, true
}

var variablePath = regexp.MustCompile(`^\$(?:([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)\})/(?:\./)?` + regexp.QuoteMeta(config.DefaultDataDir) + `/(.*)$`)

func VariablePath(word string) (string, string, bool) {
	w := strings.TrimLeft(word, "<>")
	if f := strings.Fields(w); len(f) > 0 {
		w = f[0]
	}
	m := variablePath.FindStringSubmatch(w)
	if m == nil {
		return "", "", false
	}
	switch m[1] + m[2] {
	case config.SubstrateDirEnv, config.ProjectDirEnv:
		return "", "", false
	}
	return w, m[3], true
}

func skillFileName(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch {
	case len(parts) == 1 && parts[0] != "README.md":
		return strings.TrimSuffix(parts[0], ".md"), true
	case len(parts) == 2 && parts[1] == workflow.SkillFile:
		return parts[0], true
	}
	return "", false
}

func checkSpan(name, text string) (int, int, bool) {
	s, err := workflow.ParseSkill(name, text)
	if err != nil || !s.IsCheck() {
		return 0, 0, false
	}
	return workflow.CheckScriptSpan(text)
}

func envUse(env, rest string) (string, bool) {
	if !reporeg.ShellSafePath(rest) {
		return "", false
	}
	return `"$` + env + `"/` + shq.Quote(rest), true
}

func SubstrateUse(rest string) (string, bool) {
	return envUse(config.SubstrateDirEnv, rest)
}

func PolicyUse(rest string) (string, bool) {
	return envUse(config.PolicyDirEnv, rest)
}

func envRead(env string) string {
	return `read it through "$` + env + `"`
}

func relativeFinding(file string, line int, words []string, env string) (Finding, bool) {
	var paths, uses []string
	usable := false
	for _, w := range words {
		p, rest, ok := RelativePath(w)
		if !ok {
			continue
		}
		paths = append(paths, reporeg.PathLiteral(p))
		u, ok := envUse(env, rest)
		if !ok {
			u = envRead(env)
		}
		usable = usable || ok
		uses = append(uses, u)
	}
	if len(paths) == 0 {
		return Finding{}, false
	}
	why := "reads " + strings.Join(paths, ", ") + " relative to the working directory; " + envRead(env)
	if usable {
		why = "reads " + strings.Join(paths, ", ") + " relative to the working directory; use " + strings.Join(uses, ", ")
	}
	return Finding{
		File:    file,
		Line:    line,
		Kind:    RelativeField,
		Subject: strings.Join(paths, ", "),
		Why:     why,
	}, true
}
