package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateChecksTheTrackedWorkspaceSetup(t *testing.T) {
	cases := []struct{ name, doc, want string }{
		{"no factory", "+++\ntype = \"workspace-setup\"\n+++\n", "workspace-setup.md: front matter: factory: is required"},
		{"unparsable", "+++\ntype = \"workspace-setup\"\nfactory = \n+++\n", "workspace-setup.md: front matter: not valid TOML at line 3"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := isolate(t)
			must(t, "init")
			writeFile(t, filepath.Join(dir, ".satelle", "workspace-setup.md"), c.doc)
			out, err := run(t, "", "validate")
			if err == nil {
				t.Fatalf("validate passed:\n%s", out)
			}
			if !strings.Contains(out+err.Error(), c.want) {
				t.Errorf("validate does not name %q:\n%s\n%v", c.want, out, err)
			}
			raw, _ := run(t, "", "validate", "--json")
			var got struct {
				Valid    bool     `json:"valid"`
				Problems []string `json:"problems"`
			}
			if jerr := json.Unmarshal([]byte(raw), &got); jerr != nil {
				t.Fatalf("%v\n%s", jerr, raw)
			}
			found := false
			for _, p := range got.Problems {
				found = found || strings.Contains(p, c.want)
			}
			if got.Valid || !found {
				t.Errorf("--json: %+v", got)
			}
		})
	}
}

func TestValidatePassesAValidOrAbsentWorkspaceSetup(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	if out := must(t, "validate"); !strings.Contains(out, "configuration valid") {
		t.Fatalf("no file:\n%s", out)
	}
	writeFile(t, filepath.Join(dir, ".satelle", "workspace-setup.md"), "+++\ntype = \"workspace-setup\"\n[factory]\nname = \"factory\"\norigin = \"https://github.com/example/factory\"\n[[tools]]\nname = \"git\"\ncheck = \"git --version\"\n+++\n\n# Setup\n")
	if out := must(t, "validate"); !strings.Contains(out, "configuration valid") {
		t.Fatalf("valid file:\n%s", out)
	}
}
