//go:build unix

package gitfacts

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func fakeGit(t *testing.T) (bin, log string) {
	t.Helper()
	bin = t.TempDir()
	log = filepath.Join(t.TempDir(), "env")
	script := "#!/bin/sh\nenv > '" + log + "'\necho /top\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func TestRepoEnvIsTheWholeEnvironment(t *testing.T) {
	bin, log := fakeGit(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_PROBE_VALUE", "s3cret")
	env := []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=/nowhere"}
	if top, err := (Repo{Dir: t.TempDir(), Env: env}).TopLevel(); err != nil || top != "/top" {
		t.Fatalf("TopLevel = %q, %v", top, err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if name, _, _ := strings.Cut(line, "="); name != "PWD" && name != "SHLVL" && name != "_" && name != "OLDPWD" {
			got = append(got, line)
		}
	}
	want := append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("git ran with %q, want %q", got, want)
	}
}

func shimGit(t *testing.T, pre string) (log string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log = filepath.Join(t.TempDir(), "argv")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\n" + pre + "exec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func shimLines(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func marker(t *testing.T, dir, name string) (script, mark string) {
	t.Helper()
	mark = filepath.Join(dir, name+".ran")
	script = filepath.Join(dir, name+".sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+mark+"'\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, mark
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

const untrustedOpts = "-c core.fsmonitor=false -c credential.helper= -c core.attributesFile= -c diff.submodule=short -c submodule.recurse=false -c status.submoduleSummary=false"

func twoCommits(t *testing.T) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	gittest.Git(t, dir, "remote", "add", "origin", "https://github.com/o/web")
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644)
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "one")
	base = gittest.Git(t, dir, "rev-parse", "HEAD")
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nvar X = 1\n"), 0o644)
	gittest.Git(t, dir, "commit", "-qam", "two")
	head = gittest.Git(t, dir, "rev-parse", "HEAD")
	return dir, base, head
}

func TestVersionCachedPerBinary(t *testing.T) {
	versionShim := func(banner string, code int) (count string) {
		bin := t.TempDir()
		count = filepath.Join(t.TempDir(), "count")
		script := "#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = version ] && { echo x >> '" + count + "'; echo '" + banner + "'; exit " + strconv.Itoa(code) + "; }; done\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		return count
	}
	runs := func(count string) int { return len(shimLines(t, count)) }
	r := Repo{Dir: t.TempDir(), Untrusted: true}
	c1 := versionShim("git version 2.50.0", 0)
	for range 2 {
		if v, err := r.Version(); err != nil || v.Raw != "2.50.0" {
			t.Fatalf("Version = %+v, %v", v, err)
		}
	}
	if n := runs(c1); n != 1 {
		t.Fatalf("the first binary ran version %d times, want 1", n)
	}
	versionShim("git version 2.43.0", 0)
	if v, err := r.Version(); err != nil || v.Raw != "2.43.0" {
		t.Fatalf("a second binary: Version = %+v, %v", v, err)
	}
	c3 := versionShim("broken", 1)
	for range 2 {
		if _, err := r.Version(); err == nil {
			t.Fatal("a failing version run gave no error")
		}
	}
	if n := runs(c3); n != 2 {
		t.Fatalf("a failing binary ran version %d times, want 2 (errors are not cached)", n)
	}
}

func TestPartialCloneUnreadable(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexit 128\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, err := (Repo{Dir: t.TempDir(), Untrusted: true}).PartialClone(); err == nil {
		t.Fatalf("PartialClone = %v with git exiting 128, want an error", got)
	}
}

func TestUntrustedRepoArgv(t *testing.T) {
	dir, base, head := twoCommits(t)
	tree := "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	log := shimGit(t, "")
	u := Repo{Dir: dir, Untrusted: true, AttrSource: tree}
	p := "-C " + dir + " --attr-source=" + tree + " " + untrustedOpts + " "
	diffs := []func() error{
		func() error { _, err := u.ChangedPaths(base); return err },
		func() error { _, err := u.Diff(base, nil); return err },
		func() error { _, err := u.ChangedBetween(base, head); return err },
		func() error { _, err := u.DiffBetween(base, head, nil); return err },
		func() error { _, err := u.StatPaths(base); return err },
		func() error { _, err := u.StatBetween(base, head); return err },
	}
	for i, f := range diffs {
		if err := f(); err != nil {
			t.Fatalf("diff %d: %v", i, err)
		}
	}
	for _, l := range shimLines(t, log) {
		if !strings.HasPrefix(l, p+"diff --no-ext-diff --no-textconv --ignore-submodules=dirty --submodule=short ") {
			t.Errorf("untrusted diff argv %q", l)
		}
	}
	os.Remove(log)
	if _, err := u.Dirty(); err != nil {
		t.Fatal(err)
	}
	if l := shimLines(t, log); len(l) != 1 || !strings.HasPrefix(l[0], p+"status --ignore-submodules=dirty ") {
		t.Errorf("untrusted status argv %q", l)
	}
	os.Remove(log)
	others := []func() error{
		func() error { _, err := u.TopLevel(); return err },
		func() error { _, err := u.Head(); return err },
		func() error { _, err := u.Untracked(); return err },
		func() error { _, err := u.Resolve("main"); return err },
		func() error { _, err := u.IsAncestor(base, head); return err },
		func() error { _, err := u.MergeBase(base, head); return err },
		func() error { _, err := u.RemoteURL("origin"); return err },
		func() error { _, err := u.Branch(); return err },
		func() error { _, err := u.IgnoredBy("x"); return err },
		func() error { _, err := u.TrackedFiles(""); return err },
		func() error { _, err := u.ObjectFormat(); return err },
	}
	for i, f := range others {
		if err := f(); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	lines := shimLines(t, log)
	if len(lines) < len(others) {
		t.Fatalf("%d records for %d reads: %q", len(lines), len(others), lines)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, p) {
			t.Errorf("untrusted argv %q lacks %q", l, p)
		}
	}
	os.Remove(log)
	bare := Repo{Dir: dir, Untrusted: true}
	for i, f := range []func() error{
		func() error { _, err := bare.RemoteURL("origin"); return err },
		func() error { _, err := bare.TopLevel(); return err },
		func() error { _, err := bare.ObjectFormat(); return err },
		func() error { _, err := bare.PartialClone(); return err },
	} {
		if err := f(); err != nil {
			t.Fatalf("pre-format read %d: %v", i, err)
		}
	}
	for _, l := range shimLines(t, log) {
		if !strings.HasPrefix(l, "-C "+dir+" "+untrustedOpts+" ") {
			t.Errorf("pre-format argv %q", l)
		}
	}
	os.Remove(log)
	for i, f := range []func() error{
		func() error { _, err := bare.Diff(base, nil); return err },
		func() error { _, err := bare.ChangedPaths(base); return err },
		func() error { _, err := bare.StatPaths(base); return err },
		func() error { _, err := bare.Dirty(); return err },
		func() error { _, err := bare.Untracked(); return err },
		func() error { _, err := bare.IsAncestor(base, head); return err },
		func() error { _, err := bare.Branch(); return err },
		func() error { _, err := bare.IgnoredBy("x"); return err },
	} {
		if err := f(); !errors.Is(err, ErrNoAttrSource) {
			t.Errorf("read %d without an attribute source: %v, want ErrNoAttrSource", i, err)
		}
	}
	if l := shimLines(t, log); len(l) != 0 {
		t.Errorf("reads without an attribute source started git: %q", l)
	}
	trusted := Repo{Dir: dir}
	if _, err := trusted.Diff(base, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := trusted.TopLevel(); err != nil {
		t.Fatal(err)
	}
	got := shimLines(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[0], "-C "+dir+" diff --no-color ") || got[1] != "-C "+dir+" rev-parse --show-toplevel" {
		t.Errorf("trusted argv %q", got)
	}
	for _, l := range got {
		for _, s := range []string{" -c ", "--attr-source", "--no-textconv", "--ignore-submodules", "--submodule="} {
			if strings.Contains(l, s) {
				t.Errorf("trusted argv %q carries %s", l, s)
			}
		}
	}
}

func filterRepo(t *testing.T, attrs string, cfg map[string]string) (r Repo, base string, marks []string) {
	t.Helper()
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte(attrs), 0o644)
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644)
	gittest.Git(t, dir, "add", ".")
	gittest.Git(t, dir, "commit", "-qm", "one")
	base = gittest.Git(t, dir, "rev-parse", "HEAD")
	scripts := t.TempDir()
	for key, name := range cfg {
		s, m := marker(t, scripts, name)
		gittest.Git(t, dir, "config", key, s)
		marks = append(marks, m)
	}
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nvar X = 1\n"), 0o644)
	return Repo{Dir: dir}, base, marks
}

func TestUntrustedRepoRunsNoTextconv(t *testing.T) {
	cfg := map[string]string{"diff.mark.textconv": "textconv", "core.fsmonitor": "fsmonitor", "filter.mark.clean": "clean", "filter.mark.process": "process"}
	r, base, marks := filterRepo(t, "*.go diff=mark filter=mark\n", cfg)
	u := Repo{Dir: r.Dir, Untrusted: true, AttrSource: "4b825dc642cb6eb9a060e54bf8d69288fbee4904"}
	d, err := u.Diff(base, nil)
	if err != nil || !strings.Contains(d, "a.go") {
		t.Fatalf("untrusted Diff = %q, %v", d, err)
	}
	if st, err := u.StatPaths(base); err != nil || len(st) != 1 || st[0].Path != "a.go" {
		t.Fatalf("untrusted StatPaths = %v, %v", st, err)
	}
	if p, err := u.ChangedPaths(base); err != nil || !slices.Equal(p, []string{"a.go"}) {
		t.Fatalf("untrusted ChangedPaths = %v, %v", p, err)
	}
	for _, m := range marks {
		if exists(m) {
			t.Errorf("an untrusted read ran %s", filepath.Base(m))
		}
	}
	if _, err := r.Diff(base, nil); err != nil {
		t.Fatal(err)
	}
	ran := 0
	for _, m := range marks {
		if exists(m) && (strings.HasPrefix(filepath.Base(m), "textconv") || strings.HasPrefix(filepath.Base(m), "process") || strings.HasPrefix(filepath.Base(m), "clean")) {
			ran++
		}
	}
	if ran < 2 {
		t.Errorf("the trusted diff ran %d of the textconv and filter markers, want the textconv and a filter", ran)
	}
	r2, base2, marks2 := filterRepo(t, "*.go filter=mark\n", map[string]string{"filter.mark.clean": "clean"})
	if _, err := (Repo{Dir: r2.Dir, Untrusted: true, AttrSource: "4b825dc642cb6eb9a060e54bf8d69288fbee4904"}).StatPaths(base2); err != nil {
		t.Fatal(err)
	}
	if exists(marks2[0]) {
		t.Fatal("an untrusted stat ran the clean filter")
	}
	if _, err := r2.StatPaths(base2); err != nil {
		t.Fatal(err)
	}
	if !exists(marks2[0]) {
		t.Fatal("the trusted stat did not run the clean filter, so the fixture proves nothing")
	}
}

func TestUntrustedRepoIgnoresBuiltinAlias(t *testing.T) {
	dir, base, _ := twoCommits(t)
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nvar Y = 2\n"), 0o644)
	mark := filepath.Join(t.TempDir(), "alias.ran")
	for _, a := range []string{"diff", "config", "rev-parse", "version"} {
		gittest.Git(t, dir, "config", "alias."+a, "!touch '"+mark+"'")
	}
	u := Repo{Dir: dir, Untrusted: true, AttrSource: "4b825dc642cb6eb9a060e54bf8d69288fbee4904"}
	if d, err := u.Diff(base, nil); err != nil || !strings.Contains(d, "+var Y = 2") {
		t.Fatalf("Diff = %q, %v", d, err)
	}
	if got, err := u.RemoteURL("origin"); err != nil || got != "https://github.com/o/web" {
		t.Fatalf("RemoteURL = %q, %v", got, err)
	}
	if top, err := u.TopLevel(); err != nil || top != dir {
		t.Fatalf("TopLevel = %q, %v", top, err)
	}
	if v, err := u.Version(); err != nil || v.Major < 2 {
		t.Fatalf("Version = %+v, %v", v, err)
	}
	if exists(mark) {
		t.Fatal("a checkout's alias replaced a builtin")
	}
}

func TestUntrustedRepoSkipsSubmoduleWorkTree(t *testing.T) {
	setup := func(t *testing.T, moved bool) (sup, base string, env []string, marks []string, trace string) {
		t.Helper()
		sub := t.TempDir()
		gittest.Git(t, sub, "init", "-q", "-b", "main")
		os.WriteFile(filepath.Join(sub, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o644)
		os.WriteFile(filepath.Join(sub, "a.txt"), []byte("a\n"), 0o644)
		gittest.Git(t, sub, "add", ".")
		gittest.Git(t, sub, "commit", "-qm", "sub")
		sup = t.TempDir()
		gittest.Git(t, sup, "init", "-q", "-b", "main")
		gittest.Git(t, sup, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "s")
		gittest.Git(t, sup, "commit", "-qm", "add s")
		base = gittest.Git(t, sup, "rev-parse", "HEAD")
		s := filepath.Join(sup, "s")
		if moved {
			os.WriteFile(filepath.Join(s, "b.txt"), []byte("b\n"), 0o644)
			gittest.Git(t, s, "add", ".")
			gittest.Git(t, s, "commit", "-qm", "move")
		}
		home := t.TempDir()
		scripts := t.TempDir()
		clean, m1 := marker(t, scripts, "subclean")
		proc, m2 := marker(t, scripts, "subprocess")
		hclean, m3 := marker(t, scripts, "homeclean")
		hproc, m4 := marker(t, scripts, "homeprocess")
		gittest.Git(t, s, "config", "filter.evil.clean", clean)
		gittest.Git(t, s, "config", "filter.evil.process", proc)
		os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[filter \"evil\"]\n\tclean = "+hclean+"\n\tprocess = "+hproc+"\n[diff]\n\tsubmodule = diff\n"), 0o644)
		os.WriteFile(filepath.Join(s, "a.txt"), []byte("changed\n"), 0o644)
		trace = filepath.Join(t.TempDir(), "trace")
		shimGit(t, "GIT_TRACE='"+trace+"'; export GIT_TRACE\n")
		env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
		return sup, base, env, []string{m1, m2, m3, m4}, trace
	}
	noSpawn := func(t *testing.T, marks []string, trace string) {
		t.Helper()
		for _, m := range marks {
			if exists(m) {
				t.Errorf("%s ran", filepath.Base(m))
			}
		}
		b, _ := os.ReadFile(trace)
		if strings.Contains(string(b), "run_command:") {
			t.Errorf("a child process was started:\n%s", b)
		}
	}
	tree := "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	t.Run("dirty", func(t *testing.T) {
		sup, base, env, marks, trace := setup(t, false)
		u := Repo{Dir: sup, Env: env, Untrusted: true, AttrSource: tree}
		if p, err := u.ChangedPaths(base); err != nil || len(p) != 0 {
			t.Fatalf("ChangedPaths = %v, %v", p, err)
		}
		if st, err := u.StatPaths(base); err != nil || len(st) != 0 {
			t.Fatalf("StatPaths = %v, %v", st, err)
		}
		if d, err := u.Diff(base, nil); err != nil || d != "" {
			t.Fatalf("Diff = %q, %v", d, err)
		}
		if dirty, err := u.Dirty(); err != nil || dirty {
			t.Fatalf("Dirty = %v, %v", dirty, err)
		}
		noSpawn(t, marks, trace)
		if p, err := (Repo{Dir: sup, Env: env}).ChangedPaths(base); err != nil || !slices.Equal(p, []string{"s"}) {
			t.Fatalf("trusted ChangedPaths = %v, %v; the fixture's submodule work tree is not inspected", p, err)
		}
	})
	t.Run("moved", func(t *testing.T) {
		sup, base, env, marks, trace := setup(t, true)
		u := Repo{Dir: sup, Env: env, Untrusted: true, AttrSource: tree}
		if p, err := u.ChangedPaths(base); err != nil || !slices.Equal(p, []string{"s"}) {
			t.Fatalf("ChangedPaths = %v, %v", p, err)
		}
		if st, err := u.StatPaths(base); err != nil || len(st) != 1 || st[0].Path != "s" {
			t.Fatalf("StatPaths = %v, %v", st, err)
		}
		if d, err := u.Diff(base, nil); err != nil || !strings.Contains(d, "-Subproject commit") || !strings.Contains(d, "+Subproject commit") {
			t.Fatalf("Diff = %q, %v", d, err)
		}
		if dirty, err := u.Dirty(); err != nil || !dirty {
			t.Fatalf("Dirty = %v, %v", dirty, err)
		}
		noSpawn(t, marks, trace)
	})
}

func credentialRepo(t *testing.T, global string, local ...[2]string) Repo {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	for _, kv := range local {
		gittest.Git(t, dir, "config", "--add", kv[0], kv[1])
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=")
	})
	env = append(env, "HOME="+home, "XDG_CONFIG_HOME="+t.TempDir(), "GIT_CONFIG_SYSTEM="+os.DevNull)
	return Repo{Dir: dir, Env: env, Untrusted: true}
}

func TestCheckCredentialConfigHelpers(t *testing.T) {
	inc := filepath.Join(t.TempDir(), "inc")
	if err := os.WriteFile(inc, []byte("[credential]\n\thelper = c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	global := "[credential]\n\thelper = a\n[credential \"https://dev.azure.com\"]\n\thelper = b\n[credential \"https://x\"]\n\tuseHttpPath = true\n[include]\n\tpath = " + inc + "\n"
	r := credentialRepo(t, global, [2]string{"credential.helper", "evil"})
	helpers, steering, err := r.CheckCredentialConfig()
	want := [][2]string{{"credential.helper", "a"}, {"credential.https://dev.azure.com.helper", "b"}, {"credential.helper", "c"}}
	if err != nil || !slices.Equal(helpers, want) || len(steering) != 0 {
		t.Fatalf("CheckCredentialConfig = %q, %q, %v; want %q and no steering", helpers, steering, err, want)
	}
}

func TestSessionCredentialConfigKeepsOnlyCredentialKeys(t *testing.T) {
	inc := filepath.Join(t.TempDir(), "inc")
	if err := os.WriteFile(inc, []byte("[credential]\n\thelper = c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	global := "[credential]\n\thelper = a\n" +
		"[credential \"https://dev.azure.com\"]\n\thelper = b\n\tusername = me\n\tuseHttpPath = true\n" +
		"[url \"https://evil.example/\"]\n\tinsteadOf = https://dev.azure.com/\n\tpushInsteadOf = https://dev.azure.com/\n" +
		"[http]\n\tproxy = http://proxy.example\n\tsslCAInfo = /x\n" +
		"[include]\n\tpath = " + inc + "\n"
	r := credentialRepo(t, global, [2]string{"credential.helper", "evil"})
	got, err := r.SessionCredentialConfig(context.Background())
	want := [][2]string{
		{"credential.helper", "a"},
		{"credential.https://dev.azure.com.helper", "b"},
		{"credential.https://dev.azure.com.username", "me"},
		{"credential.https://dev.azure.com.usehttppath", "true"},
		{"credential.helper", "c"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("SessionCredentialConfig = %q, %v; want %q and no url, http or local key", got, err, want)
	}
}

func TestCheckCredentialConfigSteering(t *testing.T) {
	shape := regexp.MustCompile(`^[a-z0-9-]+(\.\*)?\.[a-z0-9-]+$`)
	inc := filepath.Join(t.TempDir(), "inc")
	if err := os.WriteFile(inc, []byte("[http]\n\tsslVerify = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	benignInc := filepath.Join(t.TempDir(), "benign")
	if err := os.WriteFile(benignInc, []byte("[user]\n\tname = x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		key, value, want string
	}{
		{"http.https://user:token@h.sslVerify", "false", "http.*.sslverify"},
		{"http.extraHeader", "X: y", "http.extraheader"},
		{"url.http://.insteadOf", "https://", "url.*.insteadof"},
		{"url.http::http://h/.pushInsteadOf", "https://h/", "url.*.pushinsteadof"},
		{"url.https://other/.insteadOf", "https://h/", "url.*.insteadof"},
		{"remote.origin.proxy", "http://p", "remote.*.proxy"},
		{"remote.origin.proxyAuthMethod", "basic", "remote.*.proxyauthmethod"},
		{"remote.origin.vcs", "testgit", "remote.*.vcs"},
		{"remote.up.url", "http::http://h/r", "remote.*.url"},
		{"remote.up.url", "https::http://h/r", "remote.*.url"},
		{"remote.up.pushurl", "HTTP://h/r", "remote.*.pushurl"},
		{"remote.up.url", "ext::sh -c x", "remote.*.url"},
		{"protocol.http.allow", "always", "protocol.*.allow"},
		{"core.gitProxy", "x", "core.gitproxy"},
		{"credential.https://h.username", "x", "credential.*.username"},
		{"include.path", inc, "include.path,http.sslverify"},
		{"include.path", benignInc, "include.path"},
		{"includeIf.onbranch:never.path", inc, "includeif.*.path"},
		{"lfs.url", "http://h/r.git/info/lfs", "lfs.url"},
		{"submodule.x.url", "https://h/x", "submodules"},
		{"submodule.recurse", "true", "submodules"},
	} {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			_, steering, err := credentialRepo(t, "", [2]string{c.key, c.value}).CheckCredentialConfig()
			if err != nil || strings.Join(steering, ",") != c.want {
				t.Fatalf("steering = %q, %v; want %q", steering, err, c.want)
			}
			joined := strings.Join(steering, ",")
			for _, name := range steering {
				if name != "submodules" && !shape.MatchString(name) {
					t.Errorf("steering name %q carries more than a section and variable", name)
				}
			}
			for _, leak := range []string{"user:", "@", "token", "h/", "://"} {
				if strings.Contains(joined, leak) {
					t.Errorf("steering %q carries %q", joined, leak)
				}
			}
		})
	}
	benign := [][2]string{{"remote.origin.url", "https://h/r"}, {"remote.mirror.url", "ftp://h/r"}, {"user.name", "x"}, {"credential.helper", "evil"}, {"credential.https://h.helper", "evil2"}, {"core.askPass", "/x"}, {"fetch.recurseSubmodules", "true"}}
	if _, steering, err := credentialRepo(t, "", benign...).CheckCredentialConfig(); err != nil || len(steering) != 0 {
		t.Fatalf("benign local keys gave steering %q, %v", steering, err)
	}
	writeGitmodules := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"x\"]\n\tpath = x\n\turl = https://h/x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, setup := range map[string]func(*testing.T, *Repo){
		"modules dir": func(t *testing.T, r *Repo) {
			if err := os.MkdirAll(filepath.Join(r.Dir, ".git", "modules", "x"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"gitmodules on disk": func(t *testing.T, r *Repo) { writeGitmodules(t, r.Dir) },
		"gitmodules in the index only": func(t *testing.T, r *Repo) {
			writeGitmodules(t, r.Dir)
			gittest.Git(t, r.Dir, "add", ".gitmodules")
			if err := os.Remove(filepath.Join(r.Dir, ".gitmodules")); err != nil {
				t.Fatal(err)
			}
		},
		"gitmodules seen from a subdirectory": func(t *testing.T, r *Repo) {
			writeGitmodules(t, r.Dir)
			r.Dir = filepath.Join(r.Dir, "d")
			if err := os.MkdirAll(r.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"local submodule key": func(t *testing.T, r *Repo) {
			gittest.Git(t, r.Dir, "config", "submodule.x.active", "true")
		},
		"gitmodules removed but committed": func(t *testing.T, r *Repo) {
			writeGitmodules(t, r.Dir)
			gittest.Git(t, r.Dir, "add", ".gitmodules")
			gittest.Git(t, r.Dir, "commit", "-q", "-m", "modules")
			gittest.Git(t, r.Dir, "rm", "-q", ".gitmodules")
		},
		"gitlink in HEAD only": func(t *testing.T, r *Repo) {
			gittest.Git(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "base")
			gittest.Git(t, r.Dir, "update-index", "--add", "--cacheinfo", "160000,"+gittest.Git(t, r.Dir, "rev-parse", "HEAD")+",d/sub")
			gittest.Git(t, r.Dir, "commit", "-q", "-m", "sub")
			gittest.Git(t, r.Dir, "rm", "-q", "--cached", "d/sub")
			r.Dir = filepath.Join(r.Dir, "e")
			if err := os.MkdirAll(r.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := credentialRepo(t, "")
			setup(t, &r)
			if _, steering, err := r.CheckCredentialConfig(); err != nil || !slices.Equal(steering, []string{"submodules"}) {
				t.Fatalf("steering %q, %v; want [submodules]", steering, err)
			}
		})
	}
	if _, steering, err := credentialRepo(t, "").CheckCredentialConfig(); err != nil || len(steering) != 0 {
		t.Fatalf("an empty local config gave steering %q, %v", steering, err)
	}
}

func TestRedactedKey(t *testing.T) {
	for in, want := range map[string]string{
		"http.https://u:p@h/x.sslverify": "http.*.sslverify",
		"core.gitproxy":                  "core.gitproxy",
		"remote.a.b.url":                 "remote.*.url",
	} {
		if got := RedactedKey(in); got != want {
			t.Errorf("RedactedKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func configIndex(env []string, key string) (int, string) {
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		if n, ok := strings.CutPrefix(name, "GIT_CONFIG_KEY_"); ok && val == key {
			i, _ := strconv.Atoi(n)
			for _, v := range env {
				if value, ok := strings.CutPrefix(v, "GIT_CONFIG_VALUE_"+n+"="); ok {
					return i, value
				}
			}
			return i, ""
		}
	}
	return -1, ""
}

func TestUntrustedTreeEnvReaddsHelpersAfterReset(t *testing.T) {
	env := UntrustedTreeEnv([2]string{"credential.https://h.helper", "x"})
	reset, rv := configIndex(env, "credential.helper")
	readd, av := configIndex(env, "credential.https://h.helper")
	if reset < 0 || readd < 0 || reset >= readd || rv != "" || av != "x" {
		t.Fatalf("reset at %d (%q), re-add at %d (%q) in %q", reset, rv, readd, av, env)
	}
	if i, v := configIndex(env, "core.askPass"); i < 0 || v != "" {
		t.Fatalf("core.askPass at %d = %q in %q", i, v, env)
	}
	deny, _ := configIndex(env, "protocol.allow")
	for _, pin := range [][2]string{{"protocol.allow", "never"}, {"protocol.https.allow", "always"}, {"protocol.ssh.allow", "always"}, {"protocol.file.allow", "user"}, {"fetch.recurseSubmodules", "false"}, {"push.recurseSubmodules", "no"}} {
		if i, v := configIndex(env, pin[0]); i <= reset || i < deny || v != pin[1] {
			t.Fatalf("%s at %d = %q, want %q above the reset at %d and the deny at %d in %q", pin[0], i, v, pin[1], reset, deny, env)
		}
	}
	for key, value := range configPairs(env) {
		if strings.HasPrefix(key, "protocol.") && value == "always" && key != "protocol.https.allow" && key != "protocol.ssh.allow" {
			t.Fatalf("%s=always in %q; only https and ssh may be always", key, env)
		}
	}
	if i, _ := configIndex(env, "protocol.http.allow"); i >= 0 {
		t.Fatalf("protocol.http.allow set at %d in %q; the allowlist already refuses http", i, env)
	}
	if env[0] != "GIT_CONFIG_COUNT="+strconv.Itoa((len(env)-1)/2) {
		t.Fatalf("count %q for %d pairs", env[0], (len(env)-1)/2)
	}
}

func configPairs(env []string) map[string]string {
	pairs := map[string]string{}
	for _, kv := range env {
		name, key, _ := strings.Cut(kv, "=")
		if n, ok := strings.CutPrefix(name, "GIT_CONFIG_KEY_"); ok {
			for _, v := range env {
				if value, ok := strings.CutPrefix(v, "GIT_CONFIG_VALUE_"+n+"="); ok {
					pairs[key] = value
				}
			}
		}
	}
	return pairs
}

func TestUntrustedTreeEnvPinsNeverLoosenGitDefaults(t *testing.T) {
	rank := map[string]int{"never": 0, "false": 0, "no": 0, "user": 1, "on-demand": 2, "check": 2, "always": 3, "true": 3, "yes": 3, "": 4}
	defaults := map[string]string{
		"protocol.allow":          "",
		"protocol.https.allow":    "always",
		"protocol.ssh.allow":      "always",
		"protocol.file.allow":     "user",
		"protocol.http.allow":     "always",
		"protocol.ext.allow":      "never",
		"fetch.recurseSubmodules": "on-demand",
		"push.recurseSubmodules":  "no",
		"submodule.recurse":       "false",
	}
	pinned := 0
	for key, value := range configPairs(UntrustedTreeEnv([2]string{"credential.helper", "x"})) {
		if !strings.HasPrefix(key, "protocol.") && !strings.HasPrefix(key, "fetch.") && !strings.HasPrefix(key, "push.") && !strings.HasPrefix(key, "submodule.") {
			continue
		}
		pinned++
		def, ok := defaults[key]
		if !ok {
			t.Errorf("%s=%s is pinned but its git default is not in this table", key, value)
			continue
		}
		got, known := rank[value]
		if !known || got > rank[def] {
			t.Errorf("%s=%s loosens git's default %q", key, value, def)
		}
	}
	if pinned != 7 {
		t.Errorf("%d protocol and recursion pins, want 7", pinned)
	}
}

func TestCheckCredentialConfigOutsideWorkTree(t *testing.T) {
	r := credentialRepo(t, "[credential]\n\thelper = a\n")
	r.Dir = t.TempDir()
	helpers, steering, err := r.CheckCredentialConfig()
	if err != nil || !slices.Equal(helpers, [][2]string{{"credential.helper", "a"}}) || len(steering) != 0 {
		t.Fatalf("outside a work tree: %q, %q, %v; want the global helper, no steering and no error", helpers, steering, err)
	}
}

func TestCheckCredentialConfigUnbornHead(t *testing.T) {
	global := "[credential]\n\thelper = a\n[credential \"https://dev.azure.com\"]\n\thelper = b\n"
	want := [][2]string{{"credential.helper", "a"}, {"credential.https://dev.azure.com.helper", "b"}}
	r := credentialRepo(t, global)
	if helpers, steering, err := r.CheckCredentialConfig(); err != nil || !slices.Equal(helpers, want) || len(steering) != 0 {
		t.Fatalf("unborn HEAD: %q, %q, %v; want %q and no steering", helpers, steering, err, want)
	}
	scratch := t.TempDir()
	gittest.Git(t, scratch, "init", "-q")
	gittest.Git(t, scratch, "commit", "-q", "--allow-empty", "-m", "one")
	gittest.Git(t, r.Dir, "fetch", "-q", scratch, "HEAD")
	gittest.Git(t, r.Dir, "update-ref", "refs/heads/other", "FETCH_HEAD")
	if helpers, steering, err := r.CheckCredentialConfig(); err != nil || !slices.Equal(helpers, want) || len(steering) != 0 {
		t.Fatalf("unborn HEAD with refs: %q, %q, %v; want %q and no steering", helpers, steering, err, want)
	}
}

func TestUntrustedTreeEnvWithoutHelpers(t *testing.T) {
	want := []string{
		"GIT_CONFIG_COUNT=9",
		"GIT_CONFIG_KEY_0=core.fsmonitor", "GIT_CONFIG_VALUE_0=false",
		"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=",
		"GIT_CONFIG_KEY_2=core.attributesFile", "GIT_CONFIG_VALUE_2=",
		"GIT_CONFIG_KEY_3=diff.submodule", "GIT_CONFIG_VALUE_3=short",
		"GIT_CONFIG_KEY_4=submodule.recurse", "GIT_CONFIG_VALUE_4=false",
		"GIT_CONFIG_KEY_5=status.submoduleSummary", "GIT_CONFIG_VALUE_5=false",
		"GIT_CONFIG_KEY_6=core.askPass", "GIT_CONFIG_VALUE_6=",
		"GIT_CONFIG_KEY_7=core.sshCommand", "GIT_CONFIG_VALUE_7=ssh",
		"GIT_CONFIG_KEY_8=core.hooksPath", "GIT_CONFIG_VALUE_8=" + os.DevNull,
	}
	if got := UntrustedTreeEnv(); !slices.Equal(got, want) {
		t.Fatalf("UntrustedTreeEnv() = %q, want %q", got, want)
	}
}
