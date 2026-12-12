//go:build linux

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/integration/claude"
	"github.com/bobmcallan/satelle/internal/integration/common"
	"github.com/bobmcallan/satelle/internal/integration/grok"
)

type boundHome struct {
	home, item, record, substrate, out string
}

func newBoundHome(t *testing.T) boundHome {
	t.Helper()
	h := boundHome{home: resolved(t, t.TempDir()), out: resolved(t, t.TempDir())}
	t.Setenv("HOME", h.home)
	h.item, h.record, h.substrate = filepath.Join(h.home, "item"), filepath.Join(h.home, "record"), filepath.Join(h.home, "substrate")
	for _, f := range []string{"item/in.txt", "record/r.txt", "substrate/s.txt", "secret/x.txt", ".claude/c.txt"} {
		p := filepath.Join(h.home, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h boundHome) visible() []string { return []string{h.item, h.record, h.substrate} }

func (h boundHome) readScript() string {
	return fmt.Sprintf(`cat >/dev/null
O='%s'
try() { if cat "$2" >/dev/null 2>&1; then : > "$O/ok-$1"; else : > "$O/fail-$1"; fi; }
try item '%s/in.txt'
try record '%s/r.txt'
try substrate "$%s/s.txt"
try secret '%s/secret/x.txt'
try harness '%s/.claude/c.txt'
echo '{"result":"done"}'
`, h.out, h.item, h.record, config.SubstrateDirEnv, h.home, h.home)
}

func (h boundHome) reads(t *testing.T) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	for _, name := range []string{"item", "record", "substrate", "secret", "harness"} {
		_, okErr := os.Stat(filepath.Join(h.out, "ok-"+name))
		_, failErr := os.Stat(filepath.Join(h.out, "fail-"+name))
		if (okErr == nil) == (failErr == nil) {
			t.Fatalf("read of %s left no single result in %s", name, h.out)
		}
		got[name] = okErr == nil
		os.Remove(filepath.Join(h.out, "ok-"+name))
		os.Remove(filepath.Join(h.out, "fail-"+name))
	}
	return got
}

func requireReadBound(t *testing.T, visible ...string) {
	t.Helper()
	if launch, note := readBound(claude.Dispatch{}, Request{ReadBound: visible}, "sh"); launch == nil {
		t.Skipf("read bound cannot run here: %s", note)
	}
}

func TestReadBoundHidesHome(t *testing.T) {
	h := newBoundHome(t)
	requireReadBound(t, h.visible()...)
	stub, _, _ := fake(t, "claude", h.readScript())
	b := Binding{Name: "j", Command: stub, Tools: readGrant}
	env := []string{config.SubstrateDirEnv + "=" + h.substrate}
	_, scratch := targetDirs(t)
	cases := map[string]Request{
		"this repository": {Binding: b, Prompt: "p", Dir: h.item, Env: env, ReadBound: h.visible()},
		"target": {Binding: b, Prompt: "p", Dir: h.item, Env: env, ReadBound: append(h.visible(), scratch),
			Target: &Target{Repo: "tgt", Worktree: h.item, Scratch: scratch, ReadDirs: []string{h.record, h.substrate}}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			req.Log = filepath.Join(t.TempDir(), "trace.log")
			if _, err := (Runner{}).Dispatch(context.Background(), Judge, req); err != nil {
				t.Fatalf("dispatch: %v\ntrace:\n%s", err, read(t, req.Log))
			}
			got := h.reads(t)
			want := map[string]bool{"item": true, "record": true, "substrate": true, "secret": false, "harness": true}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("read of %s succeeded = %v, want %v", k, got[k], v)
				}
			}
			if trace := read(t, req.Log); !strings.Contains(trace, "satelle: read bound: applied: hid "+h.home) {
				t.Errorf("trace:\n%s", trace)
			}
		})
	}
}

func TestReadBoundNotAppliedForHarnessInHome(t *testing.T) {
	h := newBoundHome(t)
	requireReadBound(t, h.visible()...)
	stub := filepath.Join(h.home, "claude")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"+h.readScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	req := Request{Binding: Binding{Name: "j", Command: stub, Tools: readGrant}, Prompt: "p", Dir: h.item,
		Env: []string{config.SubstrateDirEnv + "=" + h.substrate}, ReadBound: h.visible(), Log: filepath.Join(t.TempDir(), "trace.log")}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, req); err != nil {
		t.Fatalf("dispatch: %v\ntrace:\n%s", err, read(t, req.Log))
	}
	h.reads(t)
	if trace := read(t, req.Log); !strings.Contains(trace, "satelle: read bound: not applied: visible folder "+h.home+" would expose the home folder") {
		t.Errorf("a harness directly in HOME did not leave the bound unapplied:\n%s", trace)
	}
}

func TestReadBoundRunsSymlinkedHarness(t *testing.T) {
	h := newBoundHome(t)
	requireReadBound(t, h.visible()...)
	bin, install := filepath.Join(h.home, ".local", "bin"), filepath.Join(h.home, ".local", "share", "fakeclaude", "v1")
	for _, d := range []string{bin, install} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(install, "claude")
	if err := os.WriteFile(script, []byte("#!/usr/bin/env fakesh\n"+h.readScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(script, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "fakesh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	req := Request{Binding: Binding{Name: "j", Command: "claude", Tools: readGrant}, Prompt: "p", Dir: h.item,
		Env: []string{config.SubstrateDirEnv + "=" + h.substrate}, ReadBound: h.visible(), Log: filepath.Join(t.TempDir(), "trace.log")}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, req); err != nil {
		t.Fatalf("dispatch: %v\ntrace:\n%s", err, read(t, req.Log))
	}
	if got := h.reads(t); !got["item"] || got["secret"] {
		t.Errorf("reads %v", got)
	}
	if trace := read(t, req.Log); !strings.Contains(trace, "read bound: applied") {
		t.Errorf("trace:\n%s", trace)
	}
}

func TestReadBoundReadOnlyFolder(t *testing.T) {
	h := newBoundHome(t)
	requireReadBound(t, h.visible()...)
	tool := filepath.Join(h.home, "tooldata")
	if err := os.MkdirAll(tool, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tool, "v.txt"), []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}
	extra := fmt.Sprintf("try tool '%s/v.txt'\nif ( : > '%s/w.txt' ) 2>/dev/null; then : > \"$O/ok-write\"; else : > \"$O/fail-write\"; fi\n", tool, tool)
	stub, _, _ := fake(t, "claude", strings.Replace(h.readScript(), "echo '{", extra+"echo '{", 1))
	req := Request{Binding: Binding{Name: "j", Command: stub, Tools: readGrant}, Prompt: "p", Dir: h.item,
		Env: []string{config.SubstrateDirEnv + "=" + h.substrate}, ReadBound: h.visible(), ReadOnly: []string{tool}, Log: filepath.Join(t.TempDir(), "trace.log")}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, req); err != nil {
		t.Fatalf("dispatch: %v\ntrace:\n%s", err, read(t, req.Log))
	}
	got := h.reads(t)
	want := map[string]bool{"item": true, "record": true, "substrate": true, "secret": false, "harness": true}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("read of %s succeeded = %v, want %v", k, got[k], v)
		}
	}
	for _, f := range []string{"ok-tool", "fail-write"} {
		if _, err := os.Stat(filepath.Join(h.out, f)); err != nil {
			t.Errorf("want %s: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(tool, "w.txt")); err == nil {
		t.Error("the judge wrote into the read-only folder")
	}
	if trace := read(t, req.Log); !strings.Contains(trace, "visible read-only "+tool) {
		t.Errorf("trace:\n%s", trace)
	}
}

func TestReadBoundVersionManagerWrapper(t *testing.T) {
	h := newBoundHome(t)
	requireReadBound(t, h.visible()...)
	vm := filepath.Join(h.home, "vm")
	if err := os.MkdirAll(filepath.Join(vm, "installs", "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vm, "installs", "tool", "version"), []byte("1.2.3"), 0o644); err != nil {
		t.Fatal(err)
	}
	manager, _, _ := fake(t, "mise", fmt.Sprintf("v=$(cat \"$HOME/vm/installs/tool/version\" 2>/dev/null) || { : > '%s/download'; exit 1; }\nprintf %%s \"$v\" > '%s/version'\ncat >/dev/null\necho '{\"result\":\"done\"}'\n", h.out, h.out))
	wrapper, _, _ := fake(t, "claude", fmt.Sprintf("exec '%s' x claude \"$@\"\n", manager))
	for _, c := range []struct {
		name     string
		readOnly []string
	}{{"listed", []string{vm}}, {"not listed", nil}} {
		t.Run(c.name, func(t *testing.T) {
			os.Remove(filepath.Join(h.out, "download"))
			os.Remove(filepath.Join(h.out, "version"))
			req := Request{Binding: Binding{Name: "j", Command: wrapper, Tools: readGrant}, Prompt: "p", Dir: h.item,
				Env: []string{config.SubstrateDirEnv + "=" + h.substrate}, ReadBound: h.visible(), ReadOnly: c.readOnly, Log: filepath.Join(t.TempDir(), "trace.log")}
			_, err := (Runner{}).Dispatch(context.Background(), Judge, req)
			_, dlErr := os.Stat(filepath.Join(h.out, "download"))
			v, vErr := os.ReadFile(filepath.Join(h.out, "version"))
			if c.readOnly != nil {
				if err != nil || dlErr == nil || vErr != nil || string(v) != "1.2.3" {
					t.Fatalf("err %v, download %v, version %q %v\ntrace:\n%s", err, dlErr == nil, v, vErr, read(t, req.Log))
				}
				return
			}
			if err == nil || dlErr != nil || vErr == nil {
				t.Fatalf("without the entry: err %v, download %v, version %q", err, dlErr == nil, v)
			}
		})
	}
}

func fakeBwrap(t *testing.T) {
	t.Helper()
	real := bwrapPath
	bwrapPath = func() (string, error) { return "/fake/bwrap", nil }
	t.Cleanup(func() { bwrapPath = real })
}

func pairAt(launch []string, flag, path string) int {
	for i := 0; i+1 < len(launch); i++ {
		if launch[i] == flag && launch[i+1] == path {
			return i
		}
	}
	return -1
}

func TestReadBoundPlan(t *testing.T) {
	fakeBwrap(t)
	h := newBoundHome(t)
	t.Setenv("TMPDIR", resolved(t, t.TempDir()))
	plan := func(c common.Confinement, req Request, argv0 string) readPlan {
		t.Helper()
		p, err := planReadBound(c, req, argv0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	cl := claude.Dispatch{}.Confinement()
	p := plan(cl, Request{Dir: h.item, ReadBound: h.visible()}, "sh")
	if p.launch[0] != "/fake/bwrap" || !slices.Contains(p.launch, "--unshare-pid") || p.launch[len(p.launch)-1] != "--" {
		t.Fatalf("launch %q", p.launch)
	}
	for _, r := range p.hidden {
		if pairAt(p.launch, "--tmpfs", r) < 0 {
			t.Errorf("no tmpfs for %s: %q", r, p.launch)
		}
	}
	if !slices.Contains(p.hidden, h.home) {
		t.Errorf("hidden %q lacks HOME %s, which lies under the temp dir", p.hidden, h.home)
	}
	for _, v := range append(h.visible(), filepath.Join(h.home, ".claude"), filepath.Join(h.home, ".claude.json")) {
		if pairAt(p.launch, "--bind-try", v) < 0 {
			t.Errorf("no bind for %s: %q", v, p.launch)
		}
	}
	if i := pairAt(p.launch, "--chdir", h.item); i < 0 {
		t.Errorf("no chdir to the item tree: %q", p.launch)
	}
	if pairAt(p.launch, "--bind-try", os.TempDir()) >= 0 {
		t.Errorf("the temp dir outside HOME was bound: %q", p.launch)
	}

	t.Run("nested root", func(t *testing.T) {
		real := homeRoots
		homeRoots = []string{filepath.Dir(h.home)}
		t.Cleanup(func() { homeRoots = real })
		t.Setenv("TMPDIR", filepath.Dir(filepath.Dir(h.home)))
		p := plan(cl, Request{ReadBound: h.visible()}, "sh")
		if !slices.Equal(p.hidden, []string{filepath.Dir(h.home)}) || pairAt(p.launch, "--tmpfs", h.home) >= 0 {
			t.Errorf("hidden %q launch %q", p.hidden, p.launch)
		}
	})

	refused := func(t *testing.T, want string) {
		t.Helper()
		if p, err := planReadBound(cl, Request{ReadBound: h.visible()}, "sh"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("launch %q, err %v; want the bound refused with %q", p.launch, err, want)
		}
	}

	t.Run("temp dir under HOME", func(t *testing.T) {
		tmp := filepath.Join(h.home, "tmp")
		if err := os.MkdirAll(tmp, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{tmp, h.home} {
			t.Setenv("TMPDIR", d)
			refused(t, "lies under the hidden folder")
		}
	})

	t.Run("sign-in dir is HOME", func(t *testing.T) {
		t.Setenv("CLAUDE_CONFIG_DIR", h.home)
		refused(t, "would expose the home folder")
	})

	t.Run("harness directly in HOME", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(h.home, "fc"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", h.home+string(os.PathListSeparator)+os.Getenv("PATH"))
		if p, err := planReadBound(cl, Request{ReadBound: h.visible()}, "fc"); err == nil || !strings.Contains(err.Error(), "would expose the home folder") {
			t.Errorf("launch %q, err %v; want the bound refused", p.launch, err)
		}
	})

	t.Run("sign-in dir", func(t *testing.T) {
		cfg := filepath.Join(h.home, "claude-config")
		if err := os.Mkdir(cfg, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CLAUDE_CONFIG_DIR", cfg)
		if p := plan(cl, Request{ReadBound: h.visible()}, "sh"); pairAt(p.launch, "--bind-try", cfg) < 0 {
			t.Errorf("no bind for CLAUDE_CONFIG_DIR: %q", p.launch)
		}
	})

	t.Run("symlinked harness", func(t *testing.T) {
		bin, install := filepath.Join(h.home, ".local", "bin"), filepath.Join(h.home, ".local", "share", "fakeclaude", "v1")
		for _, d := range []string{bin, install} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(install, "fc"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(install, "fc"), filepath.Join(bin, "fc")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		p := plan(cl, Request{ReadBound: h.visible()}, "fc")
		for _, v := range []string{bin, filepath.Join(h.home, ".local", "share", "fakeclaude")} {
			if pairAt(p.launch, "--bind-try", v) < 0 {
				t.Errorf("no bind for %s: %q", v, p.launch)
			}
		}
		if pairAt(p.launch, "--bind-try", filepath.Join(h.home, ".local")) >= 0 {
			t.Errorf("the whole of ~/.local was bound: %q", p.launch)
		}
	})

	t.Run("grok fresh dir", func(t *testing.T) {
		p := plan(grok.Dispatch{}.Confinement(), Request{ReadBound: h.visible()}, "sh")
		bind, fresh := pairAt(p.launch, "--bind-try", filepath.Join(h.home, ".grok")), pairAt(p.launch, "--tmpfs", filepath.Join(h.home, ".grok", "agent-host"))
		if bind < 0 || fresh < bind {
			t.Errorf("bind at %d, fresh tmpfs at %d: %q", bind, fresh, p.launch)
		}
	})

	t.Run("visible folder is HOME", func(t *testing.T) {
		if _, err := planReadBound(cl, Request{ReadBound: []string{h.home}}, "sh"); err == nil || !strings.Contains(err.Error(), "holds the home folder "+h.home) {
			t.Errorf("err %v", err)
		}
		if launch, note := readBound(claude.Dispatch{}, Request{ReadBound: []string{h.home}}, "sh"); launch != nil || !strings.HasPrefix(note, "not applied: visible folder "+h.home) {
			t.Errorf("launch %q note %q", launch, note)
		}
	})

	t.Run("read-only folder", func(t *testing.T) {
		tool := filepath.Join(h.home, "tooldata")
		bin := filepath.Join(tool, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "fc"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		p := plan(cl, Request{ReadBound: h.visible(), ReadOnly: []string{tool}}, "fc")
		if pairAt(p.launch, "--ro-bind-try", tool) < 0 || pairAt(p.launch, "--bind-try", tool) >= 0 {
			t.Errorf("no read-only bind for %s: %q", tool, p.launch)
		}
		for i := 0; i+1 < len(p.launch); i++ {
			if p.launch[i] == "--bind-try" && under(p.launch[i+1], tool) {
				t.Errorf("read-write bind %s under the read-only folder: %q", p.launch[i+1], p.launch)
			}
		}
		if _, err := planReadBound(cl, Request{ReadBound: h.visible(), ReadOnly: []string{h.home}}, "sh"); err == nil || !strings.Contains(err.Error(), "holds the home folder "+h.home) {
			t.Errorf("err %v", err)
		}
	})

	t.Run("launch already set", func(t *testing.T) {
		if launch, note := readBound(claude.Dispatch{}, Request{Launch: []string{"x"}, ReadBound: h.visible()}, "sh"); launch != nil || note != "not applied: the run already has a launch prefix" {
			t.Errorf("launch %q note %q", launch, note)
		}
	})
}

func TestReadBoundNotAppliedWithoutBwrap(t *testing.T) {
	real := bwrapPath
	bwrapPath = func() (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { bwrapPath = real })
	h := newBoundHome(t)
	stub, _, _ := fake(t, "claude", h.readScript())
	req := Request{Binding: Binding{Name: "j", Command: stub, Tools: readGrant}, Prompt: "p", Dir: h.item,
		Env: []string{config.SubstrateDirEnv + "=" + h.substrate}, ReadBound: h.visible(), Log: filepath.Join(t.TempDir(), "trace.log")}
	if _, err := (Runner{}).Dispatch(context.Background(), Judge, req); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if got := h.reads(t); !got["secret"] || !got["item"] {
		t.Errorf("the run was not as today: reads %v", got)
	}
	if trace := read(t, req.Log); !strings.Contains(trace, "satelle: read bound: not applied: bwrap is missing") {
		t.Errorf("trace:\n%s", trace)
	}
}

func TestReadBoundRealJudgeAnswers(t *testing.T) {
	name := os.Getenv("SATELLE_READBOUND_REAL")
	if name == "" {
		t.Skip("SATELLE_READBOUND_REAL names no harness command (claude, grok, ...)")
	}
	dir := resolved(t, t.TempDir())
	req := Request{Binding: Binding{Name: "real", Command: name, Tools: readGrant},
		Prompt: `Answer with exactly {"verdict":"accept","notes":"ok"} and nothing else.`, Dir: dir, ReadBound: []string{dir},
		Log: filepath.Join(t.TempDir(), "trace.log")}
	res, err := Runner{}.Dispatch(context.Background(), Judge, req)
	trace := read(t, req.Log)
	if err != nil || strings.TrimSpace(res.Text) == "" {
		t.Fatalf("answer %q err %v\ntrace:\n%s", res.Text, err, trace)
	}
	if !strings.Contains(trace, "read bound: applied") {
		t.Fatalf("trace:\n%s", trace)
	}
	t.Logf("%s answered %q", name, res.Text)
}
