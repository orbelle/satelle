package checkout

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/hosted"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkoutDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SATELLE_HOME", filepath.Join(home, ".satelle"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("SATELLE_SERVER_ENDPOINT", "none")
	t.Setenv(hosted.SessionTokenEnv, "")
	t.Setenv(config.WorkerEnv, "")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "init", "-q")
	data := filepath.Join(dir, config.DefaultDataDir)
	write(t, filepath.Join(data, "satelle.toml"), "[workflows]\ndefault = \"flow\"\n[items]\nprefix = { story = \"sto\" }\n")
	write(t, filepath.Join(data, "workflows", "flow.toml"), "[states.first]\nstart = true\n[states.last]\nterminal = true\n[[transition]]\nfrom = [\"first\"]\nto = \"last\"\n")
	return dir
}

func TestLocateFindsTheCheckout(t *testing.T) {
	dir := checkoutDir(t)
	data := filepath.Join(dir, config.DefaultDataDir)
	r := Locate(data, nil)
	if r.DataDir != data || r.Tree != dir || r.Runtime == "" || r.KeyRoot != dir {
		t.Fatalf("Locate = %+v", r)
	}
	if got := Locate(data, nil); got.Runtime != r.Runtime {
		t.Fatalf("runtime dir moved: %q then %q", r.Runtime, got.Runtime)
	}
}

func TestOpenRecordsTheSignedInPersonAndHarness(t *testing.T) {
	dir := checkoutDir(t)
	gc, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	c := hosted.Credential{ServerURL: hosted.ConfiguredServer(gc), AccessToken: "a", RefreshToken: "r", TokenType: "Bearer",
		DisplayName: "Ada", Email: "ada@example.com", PrincipalID: "usr_1", ExpiresAt: "2099-01-01T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"}
	if err := (hosted.FileStore{}).Save(c); err != nil {
		t.Fatal(err)
	}
	k, err := Open(Locate(filepath.Join(dir, config.DefaultDataDir), nil), Options{Harness: "herdr-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if k.Identity != "ada@example.com" || k.Principal != "usr_1" {
		t.Fatalf("identity %q, principal %q", k.Identity, k.Principal)
	}
	if k.Machine == "" {
		t.Fatal("no machine id")
	}
	if o := k.Ledger.Origin; o == nil || o.Harness != "herdr-test" || o.Machine != k.Machine {
		t.Fatalf("origin %+v", o)
	}
	if u := k.User(); u != "ada@example.com" {
		t.Fatalf("seat user %q", u)
	}
}
