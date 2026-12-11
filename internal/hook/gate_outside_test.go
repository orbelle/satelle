package hook

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func outsideGate(root string, temp []string) Gate {
	return Gate{Root: root, TempRoots: temp,
		Grant:  func(string) Grant { return Grant{Tree: true} },
		Seated: func() (string, bool) { return "sto_1 at local:" + root, true }}
}

func wantEdit(t *testing.T, g Gate, path string, allowed bool, contains ...string) {
	t.Helper()
	v := g.Edit(path)
	if v.Allow != allowed {
		t.Fatalf("Edit %s: allow = %v (%s), want %v", path, v.Allow, v.Reason, allowed)
	}
	for _, c := range contains {
		if !strings.Contains(v.Reason, c) {
			t.Errorf("Edit %s: reason %q, want it to contain %q", path, v.Reason, c)
		}
	}
}

func TestSeatedSessionRefusedOutsideTrees(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths")
	}
	root := newRepo(t)
	base := scratchDir(t)
	temp := filepath.Join(base, "temp")
	outside := filepath.Join(base, "outside", "f")
	g := outsideGate(root, []string{temp})

	wantEdit(t, g, outside, false, outside, "seated-session rule", "sto_1 at local:"+root, temp)
	wantRefused(t, g, "echo x > "+outside, root, outside, "seated-session rule")
	wantEdit(t, g, filepath.Join(temp, "x"), true)
	wantEdit(t, g, filepath.Join(root, "main.go"), true)

	unseated := g
	unseated.Seated = func() (string, bool) { return "", false }
	wantEdit(t, unseated, outside, true)
	unseated.Seated = nil
	wantEdit(t, unseated, outside, true)

	wantEdit(t, g, "/var/tmp/satelle-outside-probe/f", false, "seated-session rule")
	byDefault := outsideGate(root, nil)
	wantEdit(t, byDefault, "/var/tmp/satelle-outside-probe/f", true)
	wantEdit(t, byDefault, filepath.Join(os.TempDir(), "satelle-outside-probe", "f"), true)

	for _, cmd := range []string{"echo x 2>/dev/null", "echo x >/dev/stderr", "echo x >/dev/tty"} {
		if v := g.Bash(cmd, root); !v.Allow {
			t.Errorf("%q: refused (%s), want a stream device allowed", cmd, v.Reason)
		}
	}
	if st, err := os.Stat("/dev/shm"); err == nil && st.IsDir() {
		wantEdit(t, g, "/dev/shm/satelle-outside-probe", false, "seated-session rule")
	}

	dir := filepath.Dir(outside)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, g, "python3 -c pass", dir, "inline program", "seated-session rule")
	if v := unseated.Bash("python3 -c pass", dir); !v.Allow {
		t.Errorf("an unseated inline program outside the trees was refused: %s", v.Reason)
	}

	other := newRepo(t)
	fenced := outsideGate(root, []string{})
	wantEdit(t, fenced, filepath.Join(other, "f"), false, "another repository's working tree")
}

func TestStreamDevice(t *testing.T) {
	for p, want := range map[string]bool{
		"/dev/null": true, "/dev/zero": true, "/dev/full": true, "/dev/tty": true,
		"/dev/stdin": true, "/dev/stdout": true, "/dev/stderr": true,
		"/dev/fd/2": true, "/dev/pts/3": true, "/proc/self/fd/1": true, "/proc/4242/fd/2": true,
		"/dev/shm/x": false, "/dev/sda": false, "/dev": false, "/dev/fd/": false,
		"/proc/abc/fd/1": false, "/proc/1/fd/2/x": false, "/proc/1/environ": false, "/tmp/x": false,
		"/proc/self/fd/3/config.toml": false, "/dev/fd/3/x": false, "/dev/pts/ptmx": false, "/proc/self/fd/": false, "/dev/fd/x": false,
		"/proc/42/fd/pipe:[78699355]": true, "/proc/self/fd/socket:[9]": true, "/dev/fd/anon_inode:[eventfd]": true, "/proc/42/fd/pipe:[1]/x": false,
	} {
		if got := StreamDevice(p); got != want {
			t.Errorf("StreamDevice(%s) = %v, want %v", p, got, want)
		}
	}
}
