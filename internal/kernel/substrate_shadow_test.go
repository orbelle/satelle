//go:build !windows

package kernel

import (
	"path/filepath"
	"strings"
	"testing"
)

func shadowRoot(t *testing.T, extra map[string]string) *Config {
	t.Helper()
	root := sizedRoot(t)
	for rel, body := range extra {
		write(t, filepath.Join(root, filepath.FromSlash(rel)), body)
	}
	commitAll(t, root)
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func shadows(t *testing.T, cfg *Config) map[string]SubstrateFile {
	t.Helper()
	files, err := cfg.SubstrateSizes()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SubstrateShadows(files); err != nil {
		t.Fatal(err)
	}
	out := map[string]SubstrateFile{}
	for _, f := range files {
		out[f.Path] = f
		if f.Part == "" && f.Shadow != nil {
			t.Errorf("shared entry %s is marked: %+v", f.Path, *f.Shadow)
		}
	}
	return out
}

func wantShadow(t *testing.T, got map[string]SubstrateFile, path string, want SubstrateShadow) {
	t.Helper()
	f, ok := got[path]
	if !ok {
		t.Fatalf("no entry %s", path)
	}
	if f.Shadow == nil || *f.Shadow != want {
		t.Errorf("%s: shadow %+v, want %+v", path, f.Shadow, want)
	}
}

func TestSubstrateShadowIdentical(t *testing.T) {
	cfg := shadowRoot(t, map[string]string{
		"repos/x/skills/t.md":           tSkill,
		"repos/x/skills/dchk/SKILL.md":  dchkSkill,
		"repos/x/skills/dchk/ref/a.txt": dchkRef,
		"repos/x/skills/dchk/b.sh":      dchkSh,
		"repos/x/principles/a.md":       sharedA,
	})
	got := shadows(t, cfg)
	wantShadow(t, got, ".satelle/repos/x/skills/t.md", SubstrateShadow{Mark: ShadowIdentical, Shared: ".satelle/skills/t.md"})
	wantShadow(t, got, ".satelle/repos/x/skills/dchk", SubstrateShadow{Mark: ShadowIdentical, Shared: ".satelle/skills/dchk"})
	wantShadow(t, got, ".satelle/repos/x/principles/a.md", SubstrateShadow{Mark: ShadowIdentical, Shared: ".satelle/principles/a.md"})
	if f := got[".satelle/repos/x/principles/p.md"]; f.Shadow != nil {
		t.Errorf("a part principle with no shared copy is marked: %+v", *f.Shadow)
	}
}

func TestSubstrateShadowDirectoryNeedsEveryFile(t *testing.T) {
	cfg := shadowRoot(t, map[string]string{
		"repos/x/skills/dchk/SKILL.md":  dchkSkill,
		"repos/x/skills/dchk/ref/a.txt": dchkRef,
		"repos/x/skills/dchk/b.sh":      dchkSh,
		"repos/x/skills/dchk/extra.txt": "one\ntwo\n",
	})
	wantShadow(t, shadows(t, cfg), ".satelle/repos/x/skills/dchk", SubstrateShadow{Mark: ShadowDrifted, Shared: ".satelle/skills/dchk", Added: 2})
}

func TestSubstrateShadowDrifted(t *testing.T) {
	cfg := shadowRoot(t, map[string]string{
		"repos/x/skills/dchk/SKILL.md": dchkSkill,
		"repos/x/skills/dchk/b.sh":     "#!/bin/sh\necho changed\n",
		"repos/x/principles/a.md":      "PART-PRINCIPLE-A\nmore\n",
		"repos/x/skills/t/SKILL.md":    tSkill,
	})
	got := shadows(t, cfg)
	wantShadow(t, got, ".satelle/repos/x/skills/rev.md", SubstrateShadow{Mark: ShadowDrifted, Shared: ".satelle/skills/rev.md", Added: 1, Removed: 1})
	wantShadow(t, got, ".satelle/repos/x/skills/dchk", SubstrateShadow{Mark: ShadowDrifted, Shared: ".satelle/skills/dchk", Added: 1, Removed: 2})
	wantShadow(t, got, ".satelle/repos/x/principles/a.md", SubstrateShadow{Mark: ShadowDrifted, Shared: ".satelle/principles/a.md", Added: 2, Removed: 1})
	wantShadow(t, got, ".satelle/repos/x/skills/t", SubstrateShadow{Mark: ShadowDrifted, Shared: ".satelle/skills/t.md"})
}

func TestSubstrateShadowFileAgainstDirectory(t *testing.T) {
	cfg := shadowRoot(t, map[string]string{"repos/x/skills/dchk.md": dchkSkill + "tail\n"})
	wantShadow(t, shadows(t, cfg), ".satelle/repos/x/skills/dchk.md", SubstrateShadow{Mark: ShadowDrifted, Shared: ".satelle/skills/dchk", Added: 1, Removed: 3})
}

func TestLineChanges(t *testing.T) {
	big := func(mid string) string {
		var b strings.Builder
		for i := range 2000 {
			if i == 1000 {
				b.WriteString(mid)
				continue
			}
			b.WriteString("line ")
			b.WriteString(strings.Repeat("x", i%7))
			b.WriteString("\n")
		}
		return b.String()
	}
	for _, c := range []struct {
		a, b           string
		added, removed int
	}{
		{"a\nb\n", "a\nb\n", 0, 0},
		{"a\nb\nc\n", "a\nB\nc\nd\n", 2, 1},
		{"", "x\ny\n", 2, 0},
		{"x\ny\n", "", 0, 2},
		{"a", "a\n", 1, 1},
		{"a\nb\n", "b\na\n", 1, 1},
		{"a\nb\nc\nd\n", "a\nx\nc\ny\n", 2, 2},
		{big("old\n"), big("new\n"), 1, 1},
	} {
		added, removed := lineChanges([]byte(c.a), []byte(c.b))
		if added != c.added || removed != c.removed {
			t.Errorf("lineChanges(%.20q, %.20q) = +%d -%d, want +%d -%d", c.a, c.b, added, removed, c.added, c.removed)
		}
	}
}
