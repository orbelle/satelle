package reporeg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func canonT(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(r)
}

func mkdirT(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeT(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

type mapFixture struct {
	ctl, wt, other string
	common         string
}

func newMapFixture(t *testing.T) mapFixture {
	t.Helper()
	ctl := canonT(t, mkdirT(t, filepath.Join(t.TempDir(), "ctl")))
	gittest.Git(t, ctl, "init", "-q")
	gittest.Git(t, ctl, "commit", "-q", "--allow-empty", "-m", "one")
	mkdirT(t, filepath.Join(ctl, ".satelle"))
	wt := filepath.Join(canonT(t, t.TempDir()), "wt")
	gittest.Git(t, ctl, "worktree", "add", "-q", wt)
	mkdirT(t, filepath.Join(wt, ".satelle"))
	other := canonT(t, mkdirT(t, filepath.Join(t.TempDir(), "other")))
	gittest.Git(t, other, "init", "-q")
	mkdirT(t, filepath.Join(other, ".satelle"))
	return mapFixture{ctl: ctl, wt: wt, other: other, common: canonT(t, filepath.Join(ctl, ".git"))}
}

func TestLocalDir(t *testing.T) {
	f := newMapFixture(t)
	plain := mkdirT(t, filepath.Join(t.TempDir(), ".satelle"))
	Pin(plain, "")
	Pin(filepath.Join(f.other, ".satelle"), canonT(t, filepath.Join(f.other, ".git")))
	Pin(filepath.Join(f.ctl, ".satelle"), f.common)
	for name, d := range map[string]string{"no git": plain, "plain repo": filepath.Join(f.other, ".satelle"), "main checkout": filepath.Join(f.ctl, ".satelle")} {
		if got := LocalDir(d); got != d {
			t.Errorf("%s: LocalDir = %s, want %s", name, got, d)
		}
	}
	own := filepath.Join(f.wt, ".satelle")
	Pin(own, f.common)
	if got, want := LocalDir(own), filepath.Join(f.ctl, ".satelle"); got != want {
		t.Errorf("linked worktree: LocalDir = %s, want %s", got, want)
	}
	if got, want := LocalFilePath(own), filepath.Join(f.ctl, ".satelle", LocalFile); got != want {
		t.Errorf("LocalFilePath = %s, want %s", got, want)
	}
	Pin(own, "")
	if got := LocalDir(own); got != own {
		t.Errorf("pinned with no identity: LocalDir = %s, want %s", got, own)
	}
	Pin(own, canonT(t, filepath.Join(f.other, ".git")))
	if got := LocalDir(own); got != own {
		t.Errorf("pinned to another repository: LocalDir = %s, want %s", got, own)
	}
	unpinned := newMapFixture(t)
	if d := filepath.Join(unpinned.wt, ".satelle"); LocalDir(d) != d {
		t.Errorf("a worktree with no pin reads %s, want its own", LocalDir(d))
	}
	notData := mkdirT(t, filepath.Join(f.wt, "data"))
	Pin(notData, f.common)
	if got := LocalDir(notData); got != notData {
		t.Errorf("a dataDir not named .satelle: LocalDir = %s", got)
	}

	bare := filepath.Join(t.TempDir(), "x.git")
	gittest.Git(t, f.ctl, "clone", "-q", "--bare", f.ctl, bare)
	bwt := filepath.Join(canonT(t, t.TempDir()), "bwt")
	gittest.Git(t, bare, "worktree", "add", "-q", bwt)
	bd := mkdirT(t, filepath.Join(bwt, ".satelle"))
	Pin(bd, canonT(t, bare))
	if got := LocalDir(bd); got != bd {
		t.Errorf("a worktree of a bare repository: LocalDir = %s, want its own", got)
	}
}

func TestSharedLocalDirRefusesRedirects(t *testing.T) {
	cases := map[string]func(t *testing.T, f mapFixture){
		"gitfile to a foreign gitdir": func(t *testing.T, f mapFixture) {
			fake := mkdirT(t, filepath.Join(t.TempDir(), "fake"))
			writeT(t, filepath.Join(fake, "commondir"), filepath.Join(f.other, ".git")+"\n")
			writeT(t, filepath.Join(fake, "gitdir"), filepath.Join(f.wt, ".git")+"\n")
			writeT(t, filepath.Join(f.wt, ".git"), "gitdir: "+fake+"\n")
		},
		"commondir rewritten": func(t *testing.T, f mapFixture) {
			writeT(t, filepath.Join(f.common, "worktrees", "wt", "commondir"), filepath.Join(f.other, ".git")+"\n")
		},
		"back-link rewritten": func(t *testing.T, f mapFixture) {
			writeT(t, filepath.Join(f.common, "worktrees", "wt", "gitdir"), filepath.Join(f.other, ".git")+"\n")
		},
		"gitfile is a symlink": func(t *testing.T, f mapFixture) {
			g := filepath.Join(t.TempDir(), "gitfile")
			if err := os.Rename(filepath.Join(f.wt, ".git"), g); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(g, filepath.Join(f.wt, ".git")); err != nil {
				t.Fatal(err)
			}
		},
		"main .git is a symlink": func(t *testing.T, f mapFixture) {
			store := filepath.Join(mkdirT(t, filepath.Join(t.TempDir(), "store")), ".git")
			if err := os.Rename(filepath.Join(f.ctl, ".git"), store); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(store, filepath.Join(f.ctl, ".git")); err != nil {
				t.Fatal(err)
			}
		},
		"main .satelle is a symlink": func(t *testing.T, f mapFixture) {
			if err := os.RemoveAll(filepath.Join(f.ctl, ".satelle")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(f.other, ".satelle"), filepath.Join(f.ctl, ".satelle")); err != nil {
				t.Fatal(err)
			}
		},
		"self-consistent fake registry": func(t *testing.T, f mapFixture) {
			fakerepo := canonT(t, mkdirT(t, filepath.Join(t.TempDir(), "fakerepo")))
			g := mkdirT(t, filepath.Join(fakerepo, ".git", "worktrees", "wt"))
			mkdirT(t, filepath.Join(fakerepo, ".satelle"))
			writeT(t, filepath.Join(g, "commondir"), "../..\n")
			writeT(t, filepath.Join(g, "gitdir"), filepath.Join(f.wt, ".git")+"\n")
			writeT(t, filepath.Join(f.wt, ".git"), "gitdir: "+g+"\n")
			own := filepath.Join(f.wt, ".satelle")
			Pin(own, filepath.Join(fakerepo, ".git"))
			if got := LocalDir(own); got != filepath.Join(fakerepo, ".satelle") {
				t.Fatalf("the fake registry is not otherwise self-consistent: LocalDir = %s", got)
			}
		},
	}
	for name, rewrite := range cases {
		t.Run(name, func(t *testing.T) {
			f := newMapFixture(t)
			own := filepath.Join(f.wt, ".satelle")
			rewrite(t, f)
			Pin(own, f.common)
			if got := LocalDir(own); got != own {
				t.Errorf("LocalDir = %s, want the worktree's own %s", got, own)
			}
		})
	}
	t.Run("worktree .satelle is a symlink", func(t *testing.T) {
		f := newMapFixture(t)
		own := filepath.Join(f.wt, ".satelle")
		elsewhere := mkdirT(t, filepath.Join(f.wt, "elsewhere"))
		if err := os.RemoveAll(own); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, own); err != nil {
			t.Fatal(err)
		}
		Pin(own, f.common)
		if got := LocalDir(own); got != own {
			t.Errorf("LocalDir(symlinked .satelle) = %s, want %s", got, own)
		}
		if got := LocalDir(elsewhere); got != elsewhere {
			t.Errorf("LocalDir(its target) = %s, want %s", got, elsewhere)
		}
	})
}

func TestLoadSetsUndeclaredAside(t *testing.T) {
	check := func(t *testing.T, dataDir string) {
		t.Helper()
		reg, err := Load(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := reg.Local["a"]; !ok || len(reg.Local) != 1 {
			t.Errorf("Local = %v, want a only", reg.Local)
		}
		if _, ok := reg.Undeclared["b"]; !ok || len(reg.Undeclared) != 1 {
			t.Errorf("Undeclared = %v, want b only", reg.Undeclared)
		}
		if p := reg.Problems(); len(p) != 0 {
			t.Errorf("Problems = %v, want none", p)
		}
		if got := reg.UndeclaredRefs(); !slices.Equal(got, []string{"repos.b"}) {
			t.Errorf("UndeclaredRefs = %q", got)
		}
	}
	const tracked = "[repos.a]\norigin = \"https://github.com/o/a\"\n"
	const local = "[repos.a]\npath = \"/co/a\"\n[repos.b]\npath = \"/co/b\"\n"

	t.Run("plain", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, TrackedFile, tracked)
		write(t, d, LocalFile, local)
		check(t, d)
	})
	t.Run("pinned linked worktree", func(t *testing.T) {
		f := newMapFixture(t)
		own := filepath.Join(f.wt, ".satelle")
		write(t, own, TrackedFile, tracked)
		write(t, filepath.Join(f.ctl, ".satelle"), LocalFile, local)
		write(t, own, LocalFile, "[repos.a]\npath = \"/stale\"\n")
		Pin(own, f.common)
		check(t, own)
		reg, _ := Load(own)
		if reg.Local["a"].Path != "/co/a" {
			t.Errorf("the worktree read its stale copy: %v", reg.Local)
		}
	})
	t.Run("declared relative path", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, TrackedFile, tracked)
		write(t, d, LocalFile, "[repos.a]\npath = \"rel\"\n")
		reg, err := Load(d)
		if err != nil {
			t.Fatal(err)
		}
		if got := joined(reg.Problems()); !strings.Contains(got, "repos.a: path is not absolute") {
			t.Errorf("Problems = %s", got)
		}
	})
	t.Run("undeclared control character", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, TrackedFile, tracked)
		write(t, d, LocalFile, "[repos.\"x\\u001by\"]\npath = \"/co/x\"\n")
		reg, err := Load(d)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := reg.Undeclared["x\u001by"]; !ok {
			t.Fatalf("Undeclared = %v", reg.Undeclared)
		}
		refs := reg.UndeclaredRefs()
		if len(refs) != 1 || strings.Contains(refs[0], "\u001b") || !strings.Contains(refs[0], `\x1b`) {
			t.Errorf("UndeclaredRefs = %q", refs)
		}
	})
	t.Run("tracked file does not decode", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, TrackedFile, "[repos.a\n")
		write(t, d, LocalFile, local)
		reg, err := Load(d)
		if err == nil {
			t.Fatal("Load accepted an undecodable repos.toml")
		}
		if len(reg.Undeclared) != 0 || len(reg.Local) != 2 {
			t.Errorf("entries moved with no declared set: Local %v, Undeclared %v", reg.Local, reg.Undeclared)
		}
	})
}
