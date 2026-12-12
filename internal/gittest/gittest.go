package gittest

import (
	"encoding/pem"
	"fmt"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type Server struct {
	URL          string
	Bare         string
	Tagged, Head string
	Env          []string
	CAFile       string

	root, base string
}

func Env() []string {
	return []string{
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_COUNT=3",
		"GIT_CONFIG_KEY_0=core.excludesFile",
		"GIT_CONFIG_VALUE_0=" + os.DevNull,
		"GIT_CONFIG_KEY_1=gc.auto",
		"GIT_CONFIG_VALUE_1=0",
		"GIT_CONFIG_KEY_2=maintenance.auto",
		"GIT_CONFIG_VALUE_2=false",
		"GIT_AUTHOR_NAME=t",
		"GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@t",
	}
}

func Command(t testing.TB, dir string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), Env()...)
	return cmd
}

func Main(m *testing.M) int {
	for _, kv := range Env() {
		k, v, _ := strings.Cut(kv, "=")
		os.Setenv(k, v)
	}
	return m.Run()
}

func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := Command(t, dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func New(t testing.TB) *Server {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	backend := filepath.Join(Git(t, t.TempDir(), "--exec-path"), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend is not installed")
	}

	work := t.TempDir()
	Git(t, work, "init", "-q", "-b", "main")
	write(t, filepath.Join(work, "README"), "one\n")
	Git(t, work, "add", "README")
	Git(t, work, "commit", "-q", "-m", "one")
	Git(t, work, "tag", "v1")
	s := &Server{Tagged: Git(t, work, "rev-parse", "HEAD")}
	write(t, filepath.Join(work, "README"), "two\n")
	Git(t, work, "commit", "-q", "-am", "two")
	s.Head = Git(t, work, "rev-parse", "HEAD")

	root := t.TempDir()
	s.Bare = filepath.Join(root, "tool.git")
	Git(t, root, "clone", "-q", "--bare", work, s.Bare)

	srv := httptest.NewTLSServer(&cgi.Handler{
		Path: backend, Root: "/git",
		Env:        append([]string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_HTTP_MAX_REQUEST_BUFFER=100M"}, Env()...),
		InheritEnv: []string{"PATH", "HOME"},
	})
	t.Cleanup(srv.Close)

	s.CAFile = filepath.Join(t.TempDir(), "ca.pem")
	write(t, s.CAFile, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	s.root, s.base = root, srv.URL
	s.URL = srv.URL + "/git/tool.git"
	s.Env = append(Env(), "GIT_SSL_CAINFO="+s.CAFile)
	return s
}

func (s *Server) Also(t testing.TB, name string) string {
	t.Helper()
	Git(t, s.root, "clone", "-q", "--bare", s.Bare, filepath.Join(s.root, name+".git"))
	return s.base + "/git/" + name + ".git"
}

func write(t testing.TB, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const SSHHost = "satelle-test.invalid"

const SSHOwner = "test"

var sshRoots sync.Map

const sshShim = `#!/bin/sh
for a; do last=$a; done
cmd=${last%% *}
path=$(printf '%s' "${last#* }" | tr -d "'\"")
case "$cmd" in
git-upload-pack|git-receive-pack|git-upload-archive) ;;
*) echo "ssh shim: unexpected command $cmd" >&2; exit 128 ;;
esac
exec git "${cmd#git-}" "$SATELLE_SSH_ROOT/$(basename "$path")"
`

func SSHOrigin(t testing.TB, name string) (url, bare, shimDir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	v, loaded := sshRoots.LoadOrStore(t, [2]string{t.TempDir(), t.TempDir()})
	dirs := v.([2]string)
	root, shimDir := dirs[0], dirs[1]
	if !loaded {
		t.Cleanup(func() { sshRoots.Delete(t) })
		body := strings.Replace(sshShim, "$SATELLE_SSH_ROOT", root, 1)
		if err := os.WriteFile(filepath.Join(shimDir, "ssh"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	base := name
	for n := 2; ; n++ {
		bare = filepath.Join(root, name+".git")
		if _, err := os.Lstat(bare); os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("%s-%d", base, n)
	}
	Git(t, root, "init", "-q", "--bare", "-b", "main", bare)
	return "ssh://git@" + SSHHost + "/" + SSHOwner + "/" + name + ".git", bare, shimDir
}

type Registered struct{ Origin, Path string }

const factoryWorkflow = `name = "factory"

[states.registered]
start = true

[states.archived]
terminal = true

[[transition]]
from = ["registered"]
to = "archived"
`

func Factory(t testing.TB, parent string, entries map[string]Registered) string {
	t.Helper()
	dir := filepath.Join(parent, "factory")
	data := filepath.Join(dir, ".satelle")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	Git(t, dir, "init", "-q", "-b", "main")
	var tracked, local strings.Builder
	for name, e := range entries {
		tracked.WriteString("[repos." + name + "]\norigin = \"" + e.Origin + "\"\n")
		local.WriteString("[repos." + name + "]\npath = \"" + e.Path + "\"\n")
	}
	write(t, filepath.Join(data, "repos.toml"), tracked.String())
	write(t, filepath.Join(data, "repos.local.toml"), local.String())
	write(t, filepath.Join(data, "satelle.toml"), "[workflows]\ndefault = \"factory\"\n")
	write(t, filepath.Join(data, "workflows", "factory.toml"), factoryWorkflow)
	Git(t, dir, "add", ".satelle/repos.toml", ".satelle/satelle.toml", ".satelle/workflows/factory.toml")
	Git(t, dir, "commit", "-q", "-m", "registry")
	return dir
}
