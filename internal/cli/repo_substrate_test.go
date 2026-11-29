package cli

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/substrate"
	"github.com/bobmcallan/satelle/internal/substratetest"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const (
	repoSatelleReadme = ".satelle/README.md"
	repoSkillsReadme  = ".satelle/skills/README.md"
	repoTasksReadme   = ".satelle/tasks/README.md"
)

var (
	reRepoSatellePath = regexp.MustCompile(`\.satelle/[A-Za-z0-9_/.-]*[A-Za-z0-9_/-]`)
	reRepoBareMd      = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])([a-z0-9-]+\.md)`)
	reRepoSpan        = regexp.MustCompile("`([^`]+)`")
	reRepoBareMdSpan  = regexp.MustCompile(`^[a-z0-9-]+\.md$`)
	reRepoKeySpan     = regexp.MustCompile(`^([a-z_]+):`)
	reRepoFence       = regexp.MustCompile("``+[A-Za-z]*")
)

func repoSubstrateFiles(t *testing.T) []string {
	t.Helper()
	wfs, err := filepath.Glob(filepath.Join(substratetest.Root(t), "workflows", "*.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range wfs {
		out = append(out, substratetest.Rel(t, p))
	}
	if len(out) == 0 {
		t.Fatal("this repo has no workflow in .satelle/workflows")
	}
	sort.Strings(out)
	return append(out, repoSatelleReadme, repoSkillsReadme, repoTasksReadme)
}

func repoCheckFindings(t *testing.T, tree substrate.Tree) []substrate.Finding {
	t.Helper()
	root := substratetest.Root(t)
	found, err := substrate.Check(root, tree)
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range found {
		found[i].File = substratetest.Rel(t, filepath.Join(filepath.Dir(root), filepath.FromSlash(f.File)))
	}
	return found
}

func TestRepoFindingNamesMapToTheRepoPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "satelle")
	probe := filepath.Join(root, "workflows", "zz-probe.toml")
	if err := os.MkdirAll(filepath.Dir(probe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(probe, []byte("description = \"run `satelle zz-no-such-command`\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(substratetest.Env, root)
	var names []string
	for _, f := range repoCheckFindings(t, substrateTree(NewRootCmd())) {
		names = append(names, f.File)
	}
	if !slices.Contains(names, ".satelle/workflows/zz-probe.toml") {
		t.Errorf("findings under a root named satelle are named %v, want .satelle/workflows/zz-probe.toml among them", names)
	}
}

func TestRepoWorkflowsAndReadmesNameWhatExists(t *testing.T) {
	files := repoSubstrateFiles(t)
	tree := substrateTree(NewRootCmd())
	for _, f := range repoCheckFindings(t, tree) {
		if slices.Contains(files, f.File) {
			t.Errorf("%s: command, flag, topic or link: %s", f.File, f.String())
		}
	}
	readme, err := os.ReadFile(substratetest.Path(t, repoSatelleReadme))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range substrate.CheckText(repoSatelleReadme, "md", string(readme), tree, repoLinks(t)) {
		t.Errorf("%s: command, flag, topic or link: %s", repoSatelleReadme, f.String())
	}
	exists := func(rel string) bool {
		_, err := os.Stat(substratetest.Path(t, rel))
		return err == nil
	}
	for _, file := range files {
		b, err := os.ReadFile(substratetest.Path(t, file))
		if err != nil {
			t.Fatal(err)
		}
		isWorkflow := strings.HasSuffix(file, ".toml")
		for n, line := range strings.Split(string(b), "\n") {
			for _, tok := range reRepoSatellePath.FindAllString(line, -1) {
				if !exists(tok) {
					t.Errorf("%s:%d: .satelle path: %s does not exist", file, n+1, tok)
				}
			}
			rest := reRepoSatellePath.ReplaceAllString(line, " ")
			if isWorkflow {
				for _, m := range reRepoBareMd.FindAllStringSubmatch(rest, -1) {
					if !exists(".satelle/skills/" + m[1]) {
						t.Errorf("%s:%d: .md file: %s is not in .satelle/skills", file, n+1, m[1])
					}
				}
				continue
			}
			for _, m := range reRepoSpan.FindAllStringSubmatch(reRepoFence.ReplaceAllString(rest, " "), -1) {
				span := m[1]
				if reRepoBareMdSpan.MatchString(span) && !exists(path.Join(path.Dir(file), span)) {
					t.Errorf("%s:%d: .md file: %s is not in %s", file, n+1, span, path.Dir(file))
				}
				if file != repoSkillsReadme {
					continue
				}
				if k := reRepoKeySpan.FindStringSubmatch(span); k != nil && !slices.Contains(workflow.FrontmatterKeys, k[1]) {
					t.Errorf("%s:%d: frontmatter key: %s is not a key v1 reads (%s)", file, n+1, k[1], strings.Join(workflow.FrontmatterKeys, ", "))
				}
			}
		}
	}
}

func TestRepoSkillFrontmatterIsV1(t *testing.T) {
	skills, err := workflow.LoadSkills(filepath.Join(substratetest.Root(t), "skills"))
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) == 0 {
		t.Fatal("this repo has no skills")
	}
	for _, s := range skills {
		for key := range s.Meta {
			if !slices.Contains(workflow.FrontmatterKeys, key) {
				t.Errorf("%s: frontmatter key %s is not a key v1 reads (%s)", s.Path, key, strings.Join(workflow.FrontmatterKeys, ", "))
			}
		}
		for _, key := range []string{workflow.KeyName, workflow.KeyType, workflow.KeyDescription} {
			if _, ok := s.Meta[key]; !ok {
				t.Errorf("%s: frontmatter has no %s", s.Path, key)
			}
		}
	}
}
