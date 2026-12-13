package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func pinFile(t *testing.T) string {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	return kernel.OriginPinPath(r.Runtime)
}

func unpinnedOrigin(t *testing.T) string {
	t.Helper()
	dir := isolate(t)
	must(t, "init")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "init")
	gittest.Git(t, dir, "branch", "-M", "main")
	bare := filepath.Join(t.TempDir(), "origin.git")
	gittest.Git(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	gittest.Git(t, dir, "remote", "add", "origin", bare)
	gittest.Git(t, dir, "push", "-q", "origin", "main:main")
	return dir
}

func TestPinOriginRefusesEverySession(t *testing.T) {
	unpinnedOrigin(t)
	for _, c := range []struct {
		name string
		env  string
		args []string
	}{
		{"SATELLE_SESSION", "s1", nil},
		{"--session", "", []string{"--session", "s1"}},
		{"--replace", "s1", []string{"--replace"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("SATELLE_SESSION", c.env)
			_, err := run(t, "", append([]string{"project", "pin-origin"}, c.args...)...)
			if err == nil || !strings.Contains(err.Error(), "pinning the governing origin is a person's verb") {
				t.Fatalf("pin-origin with a session: %v", err)
			}
			if _, err := os.Stat(pinFile(t)); !os.IsNotExist(err) {
				t.Fatalf("a refused pin wrote %s: %v", pinFile(t), err)
			}
		})
	}
}

func TestPinOriginOnAnUnboundRepository(t *testing.T) {
	dir := unpinnedOrigin(t)
	out := must(t, "project", "pin-origin")
	b, err := os.ReadFile(pinFile(t))
	if err != nil || !strings.Contains(out, "pinned origin file:") || !strings.Contains(out, "(was none)") || !strings.Contains(out, "overrides the declared origin") || !strings.Contains(string(b), "file:") || !strings.Contains(string(b), `source = "person"`) {
		t.Fatalf("first pin: %v\n%s\n%s", err, out, b)
	}
	other := filepath.Join(t.TempDir(), "other.git")
	gittest.Git(t, dir, "init", "-q", "--bare", "-b", "main", other)
	gittest.Git(t, dir, "remote", "set-url", "origin", other)
	gittest.Git(t, dir, "push", "-q", "origin", "main:main")
	if _, err := run(t, "", "project", "pin-origin"); err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("a changed origin pinned without --replace: %v", err)
	}
	if after, _ := os.ReadFile(pinFile(t)); string(after) != string(b) {
		t.Fatalf("a refused replace rewrote the pin:\n%s", after)
	}
	out = must(t, "project", "pin-origin", "--replace")
	if !strings.Contains(out, "other.git") || !strings.Contains(out, "(was file:") {
		t.Fatalf("replace: %s", out)
	}
}

func TestPinOriginOnABoundRepositoryChecksTheProjectsRepositories(t *testing.T) {
	m := newMachine(t)
	srv := fakeserver.Start(t, testToken)
	must(t, "project", "create", "beta", "--bind", "--server", srv.URL)
	srv.BindGitHubVia("beta", "orbelle/beta", 21)

	gittest.Git(t, m.dir, "remote", "set-url", "origin", "https://github.com/orbelle/other.git")
	_, err := run(t, "", "project", "pin-origin", "--replace", "--server", srv.URL)
	if err == nil || !strings.Contains(err.Error(), "orbelle/beta") || !strings.Contains(err.Error(), "not a repository of the bound project") {
		t.Fatalf("an origin outside the project: %v", err)
	}

	gittest.Git(t, m.dir, "remote", "set-url", "origin", "https://github.com/orbelle/beta.git")
	_, err = run(t, "", "project", "pin-origin", "--replace", "--server", srv.URL)
	if err != nil && strings.Contains(err.Error(), "not a repository of the bound project") {
		t.Fatalf("the project's repository was refused: %v", err)
	}
}

func TestPinOriginNeverEchoesACredential(t *testing.T) {
	dir := unpinnedOrigin(t)
	gittest.Git(t, dir, "remote", "set-url", "origin", "https://tok-SECRET@example.invalid/o/r.git")
	out, err := run(t, "", "project", "pin-origin")
	if err == nil || !strings.Contains(err.Error(), "example.invalid/o/r") {
		t.Fatalf("an origin with userinfo: %v\n%s", err, out)
	}
	if strings.Contains(out+err.Error(), "tok-SECRET") {
		t.Fatalf("the credential was echoed:\n%s\n%v", out, err)
	}
	if _, err := os.Stat(pinFile(t)); !os.IsNotExist(err) {
		t.Fatalf("a refused pin wrote %s: %v", pinFile(t), err)
	}
}

func TestBindingRecordsTheProjectRepositories(t *testing.T) {
	newMachine(t)
	srv := fakeserver.Start(t, testToken)
	must(t, "project", "create", "beta", "--server", srv.URL)
	srv.BindGitHubVia("beta", "orbelle/beta", 21)
	must(t, "project", "bind", "beta", "--server", srv.URL)
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	b, ok, err := loadBinding(r)
	if err != nil || !ok || !slices.Equal(b.Repositories.List(), []string{"orbelle/beta"}) {
		t.Fatalf("binding after project bind = %+v, %v, %v; want repositories [orbelle/beta]", b, ok, err)
	}
	raw, _ := os.ReadFile(filepath.Join(r.Runtime, bindingFile))
	if !strings.Contains(string(raw), `repositories = ["orbelle/beta"]`) {
		t.Fatalf("project.toml does not record the repositories as an array:\n%s", raw)
	}

	srv.BindGitHubVia("beta", "orbelle/beta-site", 22)
	c, err := dial(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	refreshWorkspace(t.Context(), r, c)
	if b, _, _ = loadBinding(r); !slices.Equal(b.Repositories.List(), []string{"orbelle/beta", "orbelle/beta-site"}) {
		t.Fatalf("binding after a refresh = %+v; want both repositories", b)
	}

}

func TestPinOriginHelpDescribesTheFactoryCheck(t *testing.T) {
	isolate(t)
	out := strings.Join(strings.Fields(must(t, "project", "pin-origin", "--help")), " ")
	for _, want := range []string{"Only a factory checks its origin", "[repo] origin", ".satelle/satelle.toml", "committed on main", "refused", "naming both origins", "delivery item", "never refused", "person-only override", "refuses any named agent session"} {
		if !strings.Contains(out, want) {
			t.Errorf("pin-origin help lacks %q:\n%s", want, out)
		}
	}
	for _, gone := range []string{"factory registry", "automatic"} {
		if strings.Contains(out, gone) {
			t.Errorf("pin-origin help still says %q", gone)
		}
	}
}
