package hook

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHookFileOf(t *testing.T) {
	tree := t.TempDir()
	for _, h := range Harnesses {
		rel, err := File(h)
		if err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(tree, filepath.FromSlash(rel))
		for p := f; p != tree; p = filepath.Dir(p) {
			if _, ok := HookFileOf(tree, p); !ok {
				t.Errorf("%s: %s is not matched", h, p)
			}
		}
		if got, _ := HookFileOf(tree, f); got != h {
			t.Errorf("%s: matched as %q", rel, got)
		}
	}
	for _, p := range []string{tree, filepath.Join(tree, ".claude", "other.json"), filepath.Join(tree, "main.go"), filepath.Join(filepath.Dir(tree), ".claude", "settings.json")} {
		if h, ok := HookFileOf(tree, p); ok {
			t.Errorf("%s matched as %s", p, h)
		}
	}
	if _, ok := HookFileOf("", filepath.Join(tree, ".claude", "settings.json")); ok {
		t.Error("no tree matched")
	}
}

func TestInstalledRefusedWhateverTheSeat(t *testing.T) {
	root := newRepo(t)
	home := scratchDir(t)
	installed := filepath.Join(home, "installed.toml")
	g := Gate{Root: root, TempRoots: []string{home}, Exempt: []string{".claude/**"},
		Grant: func(string) Grant { return Grant{Tree: true} },
		Installed: func(abs, tree string) (InstalledFile, bool) {
			if h, ok := HookFileOf(tree, abs); ok {
				return InstalledFile{What: "the " + h + " hook file", Command: "satelle agents install " + h}, true
			}
			if Within(home, abs) && Within(abs, installed) || Within(installed, abs) {
				return InstalledFile{What: "a test component", Command: "satelle test install"}, true
			}
			return InstalledFile{}, false
		}}
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	hookFile := filepath.Join(root, ".claude", "settings.json")
	wantEdit(t, g, hookFile, false, "which satelle installs", "satelle story", "satelle agents install claude", "edit_exempt_paths")
	wantEdit(t, g, filepath.Join(root, ".claude", "other.json"), true)
	wantEdit(t, g, installed, false, "which satelle installs", "satelle story", "a test component")
	for _, cmd := range []string{
		"rm -rf " + root + "/.claude",
		"mv " + root + "/.claude " + root + "/x",
		"mv " + installed + " " + root + "/x",
		"ln " + installed + " " + root + "/x",
		"cp -l " + installed + " " + root + "/x",
		"ln -s " + installed + " " + root + "/l && printf x > " + root + "/l",
	} {
		wantRefused(t, g, cmd, root, "which satelle installs", "satelle story")
	}
	wantRefused(t, g, "python3 -c pass", filepath.Join(root, ".claude"), "inline program", "which satelle installs", "satelle story")
	if v := g.Bash("python3 -c pass", root); !v.Allow {
		t.Errorf("an inline program at the tree root was refused: %s", v.Reason)
	}
	if v := g.Bash("cp "+installed+" "+root+"/copy", root); !v.Allow {
		t.Errorf("a plain copy of an installed file was refused: %s", v.Reason)
	}
	unseated := g
	unseated.Grant = nil
	wantEdit(t, unseated, installed, false, "which satelle installs", "satelle story")
}
