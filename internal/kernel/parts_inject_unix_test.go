//go:build !windows

package kernel

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

func injectPart(t *testing.T, constitution bool, settings string) string {
	t.Helper()
	root := skillRoot(t, skillRepos)
	dir := filepath.Join(root, PartsDir, "x")
	if constitution {
		write(t, filepath.Join(dir, ConstitutionFile), "X CONSTITUTION\n")
	}
	write(t, filepath.Join(dir, PrinciplesDir, "p.md"), "X P\n")
	write(t, filepath.Join(dir, SkillsDir, "s.md"), "X S\n")
	write(t, filepath.Join(dir, SettingsFile), settings)
	gittest.Git(t, filepath.Dir(root), "init", "-q", "-b", "main")
	commitAll(t, root)
	return root
}

func injectPaths(fs []InjectFile) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
	}
	return out
}

func TestPartInjectCarriesCommittedBytes(t *testing.T) {
	root := injectPart(t, true, "[hook]\ninject = [\"constitution.md\", \"principles/p.md\"]\n")
	dir := filepath.Join(root, PartsDir, "x")
	write(t, filepath.Join(dir, ConstitutionFile), "DIRTY CON\n")
	write(t, filepath.Join(dir, PrinciplesDir, "p.md"), "DIRTY P\n")
	k, _ := openSkills(t, root)
	it := item.Item{ID: "i", Repo: "x"}
	got, err := k.InjectFor(it)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(k.SubstrateDir(), PartsDir, "x", ConstitutionFile), filepath.Join(k.SubstrateDir(), PartsDir, "x", PrinciplesDir, "p.md")}
	if !reflect.DeepEqual(injectPaths(got), want) {
		t.Fatalf("paths %q, want %q", injectPaths(got), want)
	}
	if string(got[0].Body) != "X CONSTITUTION\n" || string(got[1].Body) != "X P\n" {
		t.Errorf("bodies %q %q, want the committed copies", got[0].Body, got[1].Body)
	}
	rf, err := k.RuleFilesFor(it)
	if err != nil {
		t.Fatal(err)
	}
	if rf.Constitution == nil || string(got[0].Body) != string(rf.Constitution.Body) || string(got[1].Body) != string(rf.Principles["p"].Body) {
		t.Errorf("bodies differ from the judges' copy %+v", rf)
	}
}

func TestPartInjectEntries(t *testing.T) {
	root := injectPart(t, true, "[hook]\ninject = [\"constitution.md\", \"principles/p.md\"]\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Parts["x"]
	if len(p.Problems) > 0 {
		t.Fatalf("problems: %v", p.Problems)
	}
	want := []string{PartsDir + "/x/" + ConstitutionFile, PartsDir + "/x/" + PrinciplesDir + "/p.md"}
	if !reflect.DeepEqual(p.Inject, want) {
		t.Errorf("Inject %q, want %q", p.Inject, want)
	}
	k, _ := openSkills(t, root)
	got, err := k.InjectFor(item.Item{ID: "i", Repo: "x"})
	abs := []string{filepath.Join(k.SubstrateDir(), want[0]), filepath.Join(k.SubstrateDir(), want[1])}
	if err != nil || !reflect.DeepEqual(injectPaths(got), abs) {
		t.Errorf("InjectFor x: %q %v, want %q", injectPaths(got), err, abs)
	}
	for _, repo := range []string{"", reporeg.Self, "y"} {
		if got, err := k.InjectFor(item.Item{ID: "i", Repo: repo}); err != nil || got != nil {
			t.Errorf("InjectFor %q: %q %v, want nil", repo, got, err)
		}
	}

	for _, c := range []struct {
		name, settings string
		constitution   bool
		want           []string
		absent         string
	}{
		{"parent", `inject = ["../satelle.toml"]`, true, []string{"inject entry '../satelle.toml' is not this part's constitution.md"}, ""},
		{"dot", `inject = ["./constitution.md"]`, true, []string{"inject entry './constitution.md' is not this part's", "write it relative to the part, as constitution.md"}, ""},
		{"missing principle", `inject = ["principles/missing.md"]`, true, []string{"inject entry 'principles/missing.md' is not this part's"}, ""},
		{"in neither", `inject = ["principles/missing.md"]`, true, []string{"inject entry 'principles/missing.md' is not this part's", "nor the shared .satelle/ one"}, ""},
		{"skill", `inject = ["skills/s.md"]`, true, []string{"inject entry 'skills/s.md' is not this part's", "entries are relative to the part, as constitution.md or principles/<name>.md"}, ""},
		{"no constitution", `inject = ["constitution.md"]`, false, []string{"inject entry constitution.md is not this part's"}, ""},
		{"satelle prefix", `inject = [".satelle/constitution.md"]`, true, []string{"inject entry '.satelle/constitution.md' is not this part's", "write it relative to the part, as constitution.md"}, ""},
		{"satelle part prefix", `inject = [".satelle/repos/x/principles/p.md"]`, true, []string{"write it relative to the part, as principles/p.md"}, ""},
		{"satelle prefix no constitution", `inject = [".satelle/constitution.md"]`, false, []string{"entries are relative to the part, as constitution.md or principles/<name>.md"}, "write it relative to the part"},
		{"repeat", `inject = ["principles/p.md", "principles/p.md"]`, true, []string{"inject entry 'principles/p.md' is listed twice"}, ""},
		{"unknown key", "refresh = true", true, []string{"unknown key hook.refresh"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := injectPart(t, c.constitution, "[hook]\n"+c.settings+"\n")
			write(t, filepath.Join(root, PrinciplesDir, "other.md"), "SHARED OTHER\n")
			commitAll(t, root)
			cfg, err := LoadConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			probs := cfg.Parts["x"].Problems
			if len(probs) != 1 {
				t.Fatalf("problems %v, want one", probs)
			}
			msg := probs[0].Error()
			if !strings.HasPrefix(msg, PartsDir+"/x/"+SettingsFile+": ") || reporeg.HasUnsafe(msg) {
				t.Errorf("problem %q, want it under %s/x/%s", msg, PartsDir, SettingsFile)
			}
			for _, w := range c.want {
				if !strings.Contains(msg, w) {
					t.Errorf("problem %q, want %q", msg, w)
				}
			}
			if c.absent != "" && strings.Contains(msg, c.absent) {
				t.Errorf("problem %q, want no %q", msg, c.absent)
			}
			if cfg.PartInject()["x"] != nil {
				t.Errorf("a broken part is in PartInject")
			}
			k, _ := openSkills(t, root)
			if got, err := k.InjectFor(item.Item{ID: "i", Repo: "x"}); !Refused(err) || got != nil {
				t.Errorf("InjectFor: %q %v, want a refusal", got, err)
			}
		})
	}

	for _, settings := range []string{"", "[hook]\ninject = []\n", "[workflows]\n"} {
		root := injectPart(t, true, settings)
		cfg, err := LoadConfig(root)
		if err != nil || len(cfg.Parts["x"].Problems) > 0 || cfg.Parts["x"].Inject != nil {
			t.Errorf("settings %q: %v %+v", settings, err, cfg.Parts["x"])
		}
	}
}

func TestPartInjectResolvesShared(t *testing.T) {
	check := func(t *testing.T, root string, wantRel, wantBody []string) {
		t.Helper()
		cfg, err := LoadConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		if probs := cfg.Parts["x"].Problems; len(probs) > 0 {
			t.Fatalf("problems: %v", probs)
		}
		if _, ok := cfg.Unresolved()["x"]; ok {
			t.Errorf("x is unresolved: %v", cfg.Unresolved())
		}
		if !reflect.DeepEqual(cfg.Parts["x"].Inject, wantRel) {
			t.Errorf("Inject %q, want %q", cfg.Parts["x"].Inject, wantRel)
		}
		k, _ := openSkills(t, root)
		var abs []string
		for _, r := range wantRel {
			abs = append(abs, filepath.Join(k.SubstrateDir(), filepath.FromSlash(r)))
		}
		for name, inject := range map[string]func(item.Item) ([]InjectFile, error){"kernel": k.InjectFor, "config": cfg.InjectFor} {
			got, err := inject(item.Item{ID: "i", Repo: "x"})
			if err != nil {
				t.Fatalf("%s InjectFor: %v", name, err)
			}
			if !reflect.DeepEqual(injectPaths(got), abs) {
				t.Errorf("%s paths %q, want %q", name, injectPaths(got), abs)
			}
			var bodies []string
			for _, f := range got {
				bodies = append(bodies, string(f.Body))
			}
			if !reflect.DeepEqual(bodies, wantBody) {
				t.Errorf("%s bodies %q, want %q", name, bodies, wantBody)
			}
		}
	}

	t.Run("shared only", func(t *testing.T) {
		root := injectPart(t, false, "[hook]\ninject = [\"principles/p.md\", \"principles/q.md\"]\n")
		write(t, filepath.Join(root, PrinciplesDir, "q.md"), "SHARED Q\n")
		commitAll(t, root)
		check(t, root, []string{PartsDir + "/x/" + PrinciplesDir + "/p.md", PrinciplesDir + "/q.md"}, []string{"X P\n", "SHARED Q\n"})
	})

	t.Run("part without rule files", func(t *testing.T) {
		root := injectPart(t, false, "[hook]\ninject = [\"principles/q.md\"]\n")
		gittest.Git(t, filepath.Dir(root), "rm", "-q", filepath.Join(root, PartsDir, "x", PrinciplesDir, "p.md"))
		write(t, filepath.Join(root, PrinciplesDir, "q.md"), "SHARED Q\n")
		commitAll(t, root)
		check(t, root, []string{PrinciplesDir + "/q.md"}, []string{"SHARED Q\n"})
	})

	t.Run("part wins", func(t *testing.T) {
		root := injectPart(t, true, "[hook]\ninject = [\"constitution.md\", \"principles/p.md\"]\n")
		write(t, filepath.Join(root, ConstitutionFile), "SHARED CON\n")
		write(t, filepath.Join(root, PrinciplesDir, "p.md"), "SHARED P\n")
		commitAll(t, root)
		check(t, root, []string{PartsDir + "/x/" + ConstitutionFile, PartsDir + "/x/" + PrinciplesDir + "/p.md"}, []string{"X CONSTITUTION\n", "X P\n"})
	})

	t.Run("shared constitution", func(t *testing.T) {
		root := injectPart(t, false, "[hook]\ninject = [\"constitution.md\"]\n")
		write(t, filepath.Join(root, ConstitutionFile), "SHARED CON\n")
		commitAll(t, root)
		check(t, root, []string{ConstitutionFile}, []string{"SHARED CON\n"})
	})
}

func TestPartInjectResolvesOwnerName(t *testing.T) {
	root := injectPart(t, true, "[hook]\ninject = [\"constitution.md\"]\n")
	k, _ := openSkills(t, root)
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(k.SubstrateDir(), PartsDir, "x", ConstitutionFile)}
	for name, inject := range map[string]func(item.Item) ([]InjectFile, error){"kernel": k.InjectFor, "config": cfg.InjectFor} {
		for _, repo := range []string{"x", "o/x"} {
			got, err := inject(item.Item{ID: "i", Repo: repo})
			if err != nil {
				t.Fatalf("%s %s: %v", name, repo, err)
			}
			if !reflect.DeepEqual(injectPaths(got), want) || string(got[0].Body) != "X CONSTITUTION\n" {
				t.Errorf("%s repo %s: inject %q, want x's committed constitution %q", name, repo, injectPaths(got), want)
			}
		}
	}
}
