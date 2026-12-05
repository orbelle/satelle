package remotedef

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/substratetest"
)

const minimalV1 = `version = 1
provider = "docker-local"
satelle_version = "0.0.709"

[drive]
kind = "item"
`

const taskV1 = `version = 1
provider = "fly-sprite"
satelle_version = "0.0.709"

[drive]
kind = "task"
task = "sweep"
`

func hasKey(fs []Finding, key string) bool {
	return slices.ContainsFunc(fs, func(f Finding) bool { return f.Key == key })
}

func TestFullV1ValidatesClean(t *testing.T) {
	b, err := os.ReadFile("testdata/full.v1.remote.toml")
	if err != nil {
		t.Fatal(err)
	}
	if fs := Validate(b); len(fs) != 0 {
		t.Fatalf("findings = %+v", fs)
	}
	def, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if def.Machine.Swap != "8G" || def.Setup.OnCreate[0] != "apt-get install -y jq" || len(def.Repos) != 1 ||
		def.Network.Allow[0] != "api.anthropic.com" || *def.Lifecycle.MaxNodes != 2 || def.Drive.Task != "pr-approve" {
		t.Fatalf("decoded = %+v", def)
	}
}

func TestEveryTestdataAndRepoDefinitionValidates(t *testing.T) {
	paths, _ := filepath.Glob("testdata/*.toml")
	repo := substratetest.Glob(t, ".satelle/remotes/*/remote.toml")
	if !slices.Contains(repo, filepath.FromSlash(substratetest.Path(t, ".satelle/remotes/docker-probe/remote.toml"))) {
		t.Fatalf("the repo's definitions %v miss docker-probe", repo)
	}
	paths = append(paths, repo...)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if fs := Errors(Validate(b)); len(fs) != 0 {
			t.Errorf("%s: %s", p, FormatFindings(fs))
		}
	}
}

const checkoutV1 = `version = 1
provider = "docker-local"
satelle_version = "0.0.709"

[drive]
kind = "task"
task = "sweep"
checkout = true
`

func TestMinimalDefinitionsValidateClean(t *testing.T) {
	for _, body := range []string{minimalV1, taskV1, checkoutV1} {
		if fs := Validate([]byte(body)); len(fs) != 0 {
			t.Errorf("findings = %+v for\n%s", fs, body)
		}
	}
}

func TestV1FieldFindings(t *testing.T) {
	const sentinel = "SENTINEL_V1_5e2a"
	withRepo := minimalV1 + "[[repo]]\nurl = \"https://github.com/a/b\"\nref = \"main\"\n"
	cases := []struct{ name, body, key string }{
		{"missing version", strings.Replace(minimalV1, "version = 1\n", "", 1), "version"},
		{"version 2", strings.Replace(minimalV1, "version = 1", "version = 2", 1), "version"},
		{"missing provider", strings.Replace(minimalV1, "provider = \"docker-local\"\n", "", 1), "provider"},
		{"unknown provider", strings.Replace(minimalV1, `provider = "docker-local"`, `provider = "`+sentinel+`"`, 1), "provider"},
		{"bad satelle_version", strings.Replace(minimalV1, `"0.0.709"`, `"`+sentinel+`"`, 1), "satelle_version"},
		{"bad name", "name = \"" + sentinel + "\"\n" + minimalV1, "name"},
		{"unknown top-level key", "colour = \"" + sentinel + "\"\n" + minimalV1, "colour"},
		{"identity is not v1", minimalV1 + "[identity]\nprincipal = \"bot\"\n", "identity"},
		{"trigger is not v1", minimalV1 + "[trigger]\non = \"x\"\n", "trigger"},
		{"environment is not v1", "environment = \"prd\"\n" + minimalV1, "environment"},
		{"swap without a unit", minimalV1 + "[machine]\nswap = \"8\"\n", "machine.swap"},
		{"empty region", minimalV1 + "[machine]\nregion = \"\"\n", "machine.region"},
		{"image as a number", minimalV1 + "[machine]\nimage = 7\n", "machine.image"},
		{"unknown machine key", minimalV1 + "[machine]\ncpus = 4\n", "machine.cpus"},
		{"setup command as argv", minimalV1 + "[setup]\non_create = [[\"make\"]]\n", "setup.on_create[0]"},
		{"empty setup command", minimalV1 + "[setup]\npost_start = [\" \"]\n", "setup.post_start[0]"},
		{"secrets provider", minimalV1 + "[secrets]\nprovider = \"" + sentinel + "\"\n", "secrets.provider"},
		{"bad name key", minimalV1 + "[secrets]\nnames = [\"" + sentinel + "-x\"]\n", "secrets.names[0]"},
		{"duplicate name", minimalV1 + "[secrets]\nnames = [\"A\", \"A\"]\n", "secrets.names[1]"},
		{"override also a name", withRepo + "[secrets]\nnames = [\"A\"]\n[secrets.override]\nA = { provider = \"github-app\", permissions = { contents = \"read\" } }\n", "secrets.override.A"},
		{"satelle override refused", minimalV1 + "[secrets.override]\nA = \"satelle:" + sentinel + "\"\n", "secrets.override.A"},
		{"override in neither form", minimalV1 + "[secrets.override]\nA = \"" + sentinel + "\"\n", "secrets.override.A"},
		{"github-app with no repo", minimalV1 + "[secrets.override]\nA = { provider = \"github-app\", permissions = { contents = \"read\" } }\n", "secrets.override.A"},
		{"github-app with no permissions", withRepo + "[secrets.override]\nGH_TOKEN = { provider = \"github-app\" }\n", "secrets.override.GH_TOKEN.permissions"},
		{"bad permission level", withRepo + "[secrets.override]\nGH_TOKEN = { provider = \"github-app\", permissions = { contents = \"" + sentinel + "\" } }\n", "secrets.override.GH_TOKEN.permissions.contents"},
		{"bad scope", minimalV1 + "[lifecycle]\nscope = \"" + sentinel + "\"\n", "lifecycle.scope"},
		{"secrets names on a job scope", minimalV1 + "[secrets]\nnames = [\"A\"]\n[lifecycle]\nscope = \"job\"\n", "lifecycle.scope"},
		{"secrets override on a job scope", withRepo + "[secrets.override]\nA = { provider = \"github-app\", permissions = { contents = \"read\" } }\n[lifecycle]\nscope = \"job\"\n", "lifecycle.scope"},
		{"bad idle_destroy", minimalV1 + "[lifecycle]\nidle_destroy = \"" + sentinel + "\"\n", "lifecycle.idle_destroy"},
		{"max_nodes zero", minimalV1 + "[lifecycle]\nmax_nodes = 0\n", "lifecycle.max_nodes"},
		{"keep_warm on an item drive", minimalV1 + "[lifecycle]\nkeep_warm = 1\n", "lifecycle.keep_warm"},
		{"keep_warm above max_nodes", taskV1 + "[lifecycle]\nkeep_warm = 3\nmax_nodes = 2\n", "lifecycle.keep_warm"},
		{"drive kind unknown", strings.Replace(minimalV1, `kind = "item"`, `kind = "story"`, 1), "drive.kind"},
		{"drive kind missing", strings.Replace(minimalV1, "kind = \"item\"\n", "", 1), "drive.kind"},
		{"task on an item drive", minimalV1 + "task = \"x\"\n", "drive.task"},
		{"task kind needs a task", strings.Replace(minimalV1, `kind = "item"`, `kind = "task"`, 1), "drive.task"},
		{"checkout on an item drive", minimalV1 + "checkout = true\n", "drive.checkout"},
		{"checkout on a sprite", taskV1 + "checkout = true\n", "drive.checkout"},
		{"repo with a credential", minimalV1 + "[[repo]]\nurl = \"https://u:" + sentinel + "@github.com/a/b\"\nref = \"main\"\n", "repo[0].url"},
		{"repo over ssh", minimalV1 + "[[repo]]\nurl = \"ssh://github.com/a/b\"\nref = \"main\"\n", "repo[0].url"},
		{"ref as an option", minimalV1 + "[[repo]]\nurl = \"https://github.com/a/b\"\nref = \"-" + sentinel + "\"\n", "repo[0].ref"},
		{"network allow", minimalV1 + "[network]\nallow = [\"https://" + sentinel + "\"]\n", "network.allow[0]"},
		{"credential in setup", minimalV1 + "[setup]\napi_token = \"" + sentinel + "\"\n", "setup.api_token"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := Validate([]byte(c.body))
			if len(Errors(fs)) == 0 || !hasKey(fs, c.key) {
				t.Fatalf("want an error at %q; findings=%+v", c.key, fs)
			}
			if b, _ := json.Marshal(fs); strings.Contains(string(b), sentinel) {
				t.Errorf("a finding echoes the submitted value: %s", b)
			}
			if _, err := Parse([]byte(c.body)); err == nil || !strings.Contains(err.Error(), c.key+": ") {
				t.Errorf("Parse = %v, want a refusal naming %q", err, c.key)
			}
		})
	}
}

func TestSecretsProviderVaultRetired(t *testing.T) {
	vault := minimalV1 + "[secrets]\nprovider = \"satelle\"\nnames = [\"A\"]\n[lifecycle]\nscope = \"run\"\n"
	fs := Errors(Validate([]byte(vault)))
	if !slices.ContainsFunc(fs, func(f Finding) bool {
		return f.Key == "secrets.provider" && strings.Contains(f.Message, "satelle vault") &&
			strings.Contains(f.Message, "retired") && strings.Contains(f.Message, "untracked .satelle/.env")
	}) {
		t.Fatalf("want secrets.provider naming the satelle vault as retired and the untracked .satelle/.env; findings=%+v", fs)
	}
	if _, err := Parse([]byte(vault)); err == nil || !strings.Contains(err.Error(), "secrets.provider: ") || !strings.Contains(err.Error(), "retired") {
		t.Errorf("Parse = %v, want a refusal naming secrets.provider as retired", err)
	}

	none := minimalV1 + "[secrets]\nnames = [\"A\"]\n[lifecycle]\nscope = \"run\"\n"
	if fs := Validate([]byte(none)); len(fs) != 0 {
		t.Errorf("no provider: findings = %+v", fs)
	}
	if _, err := Parse([]byte(none)); err != nil {
		t.Errorf("no provider: Parse = %v", err)
	}
}

func TestSatelleOverrideRefused(t *testing.T) {
	body := []byte(minimalV1 + "[secrets.override]\nA = \"satelle:A\"\n")
	fs := Errors(Validate(body))
	if !slices.ContainsFunc(fs, func(f Finding) bool {
		return f.Key == "secrets.override.A" && strings.Contains(f.Message, "satelle no longer holds team values") &&
			strings.Contains(f.Message, ".satelle/.env")
	}) {
		t.Fatalf("want secrets.override.A saying satelle no longer holds team values and naming .satelle/.env; findings=%+v", fs)
	}
	if _, err := Parse(body); err == nil || !strings.Contains(err.Error(), "secrets.override.A: ") {
		t.Errorf("Parse = %v, want a refusal naming secrets.override.A", err)
	}
}

func TestGitHubAppOverrideAccepted(t *testing.T) {
	body := []byte(minimalV1 + "[[repo]]\nurl = \"https://github.com/a/b\"\nref = \"main\"\n" +
		"[secrets.override]\nGH_TOKEN = { provider = \"github-app\", permissions = { contents = \"read\", pull_requests = \"write\" } }\n")
	if fs := Validate(body); len(fs) != 0 {
		t.Fatalf("findings = %+v", fs)
	}
	def, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	got := def.SecretEntries()
	if len(got) != 1 || got[0].Key != "GH_TOKEN" || got[0].Source != SourceRunToken {
		t.Fatalf("entries = %+v", got)
	}
	if p := got[0].Permissions; len(p) != 2 || p["contents"] != "read" || p["pull_requests"] != "write" {
		t.Errorf("permissions = %+v", p)
	}
}

func TestSecretsRequireRunScope(t *testing.T) {
	job := minimalV1 + "[secrets]\nnames = [\"A\"]\n[lifecycle]\nscope = \"job\"\n"
	fs := Errors(Validate([]byte(job)))
	if !slices.ContainsFunc(fs, func(f Finding) bool {
		return f.Key == "lifecycle.scope" && strings.Contains(f.Message, "[lifecycle] scope") && strings.Contains(f.Message, "[secrets]")
	}) {
		t.Fatalf("want lifecycle.scope naming [lifecycle] scope and [secrets]; findings=%+v", fs)
	}
	for name, body := range map[string]string{
		"secrets on a run scope":   minimalV1 + "[secrets]\nnames = [\"A\"]\n[lifecycle]\nscope = \"run\"\n",
		"job scope with no secret": minimalV1 + "[lifecycle]\nscope = \"job\"\n",
	} {
		if fs := Validate([]byte(body)); len(fs) != 0 {
			t.Errorf("%s: findings = %+v", name, fs)
		}
	}
}

func TestEmptyBodyReportsWhatIsRequired(t *testing.T) {
	fs := Validate(nil)
	for _, key := range []string{"version", "provider", "satelle_version", "drive.kind"} {
		if !hasKey(fs, key) {
			t.Errorf("missing finding for %q: %+v", key, fs)
		}
	}
}

func TestMalformedTOMLNamesPositionOnly(t *testing.T) {
	const sentinel = "SENTINEL_PARSE_5d2b"
	fs := Validate([]byte("satelle_version = \"" + sentinel + "\nname = ["))
	if !hasKey(fs, "parse") || !strings.Contains(fs[0].Message, "line 1") {
		t.Fatalf("findings = %+v", fs)
	}
	if b, _ := json.Marshal(fs); strings.Contains(string(b), sentinel) {
		t.Fatalf("parse finding echoed the input: %s", b)
	}
}

const commandV1 = `version = 1
provider = "command"
satelle_version = "0.0.709"

[drive]
kind = "item"

[connect]
check = ["node-cli", "check"]
start = ["node-cli", "start", "{node}"]
network = ["node-cli", "network", "{node}"]
copy_in = ["node-cli", "copy", "{src}", "{node}:{dst}"]
exec = ["node-cli", "exec", "{node}", "--"]
stop = ["node-cli", "stop", "{node}"]
`

func TestCommandDefinition(t *testing.T) {
	if fs := Validate([]byte(commandV1)); len(fs) != 0 {
		t.Fatalf("findings = %+v", fs)
	}
	if fs := Validate([]byte(commandV1 + "\n[network]\nallow = [\"example.com\"]\n")); len(fs) != 0 {
		t.Fatalf("an allow list applied by [connect] network: findings = %+v", fs)
	}
	def, err := Parse([]byte(commandV1))
	if err != nil {
		t.Fatal(err)
	}
	if def.Provider != ProviderCommand || def.Connect.Exec[2] != "{node}" || def.Connect.Network[2] != "{node}" || def.Connect.CopyIn[3] != "{node}:{dst}" {
		t.Fatalf("decoded = %+v", def)
	}
	drop := func(key string) string {
		return regexp.MustCompile(`(?m)^`+key+` = .*\n`).ReplaceAllString(commandV1, "")
	}
	for _, c := range []struct {
		name, body, key, msg string
	}{
		{"no start", drop("start"), "connect.start", "required"},
		{"no copy_in", drop("copy_in"), "connect.copy_in", "required"},
		{"no exec", drop("exec"), "connect.exec", "required"},
		{"no stop", drop("stop"), "connect.stop", "required"},
		{"empty stop", strings.Replace(commandV1, `stop = ["node-cli", "stop", "{node}"]`, `stop = []`, 1), "connect.stop", "required"},
		{"empty argv0", strings.Replace(commandV1, `stop = ["node-cli",`, `stop = [" ",`, 1), "connect.stop[0]", "is empty"},
		{"no network", drop("network"), "connect.network", "required: [connect] network"},
		{"allow without network", drop("network") + "\n[network]\nallow = [\"example.com\"]\n", "connect.network", "required: [connect] network"},
		{"network placeholder", strings.Replace(commandV1, `"network", "{node}"]`, `"network", "{src}"]`, 1), "connect.network[2]", "names {src}"},
		{"unknown placeholder", strings.Replace(commandV1, `"stop", "{node}"]`, `"stop", "{nodes}"]`, 1), "connect.stop[2]", "names {nodes}, which satelle does not substitute"},
		{"src outside copy_in", strings.Replace(commandV1, `"exec", "{node}", "--"]`, `"exec", "{src}"]`, 1), "connect.exec[2]", "names {src}"},
		{"copy_in without dst", strings.Replace(commandV1, `"{node}:{dst}"`, `"{node}"`, 1), "connect.copy_in", "names no {dst}"},
		{"not a list", strings.Replace(commandV1, `exec = ["node-cli", "exec", "{node}", "--"]`, `exec = "node-cli exec {node}"`, 1), "connect.exec", "must be a list"},
		{"connect on docker-local", minimalV1 + "\n[connect]\nstart = [\"x\"]\n", "connect", `belongs to provider "command" only`},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs := Errors(Validate([]byte(c.body)))
			if !slices.ContainsFunc(fs, func(f Finding) bool { return f.Key == c.key && strings.Contains(f.Message, c.msg) }) {
				t.Fatalf("findings = %+v, want %s: %s", fs, c.key, c.msg)
			}
			if _, err := Parse([]byte(c.body)); err == nil || !strings.Contains(err.Error(), c.key) {
				t.Fatalf("Parse = %v, want a refusal naming %s", err, c.key)
			}
		})
	}
}
