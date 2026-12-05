package setuplist

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/reporeg"
)

const valid = `+++
type = "workspace-setup"
workspace = "acme"

[factory]
name = "factory"
origin = "https://github.com/example/factory"
base = "main"

[[repos]]
name = "alpha"
origin = "https://github.com/example/alpha"
base = "main"

[[repos]]
name = "beta"
origin = "git@github.com:example/beta.git"

[[tools]]
name = "git"
why = "clones and worktrees"
check = "git --version"

[[tools]]
name = "go"
check = "go version"
+++

# Setting up this machine

Install Git first. This body is free prose: owner = "x" is not read.
`

func TestParseReadsTheFrontMatterAndIgnoresTheBody(t *testing.T) {
	c, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	want := Checklist{
		Type:      Type,
		Workspace: "acme",
		Factory:   Repo{Name: "factory", Entry: reporeg.Entry{URL: "https://github.com/example/factory", Base: "main"}},
		Repos: []Repo{
			{Name: "alpha", Entry: reporeg.Entry{URL: "https://github.com/example/alpha", Base: "main"}},
			{Name: "beta", Entry: reporeg.Entry{URL: "git@github.com:example/beta.git"}},
		},
		Tools: []Tool{{Name: "git", Why: "clones and worktrees", Check: "git --version"}, {Name: "go", Check: "go version"}},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}
}

func TestParseRefusesNamingTheField(t *testing.T) {
	factory := "[factory]\nname = \"factory\"\norigin = \"https://github.com/example/factory\"\n"
	head := "+++\ntype = \"workspace-setup\"\n" + factory
	repo := func(body string) string { return head + "[[repos]]\n" + body + "+++\n" }
	cases := []struct{ name, doc, want string }{
		{"no opening line", "type = \"workspace-setup\"\n", "does not open with a +++"},
		{"unterminated", "+++\ntype = \"workspace-setup\"\n", "no closing +++"},
		{"bad toml", "+++\ntype = \"workspace-setup\"\nworkspace = \n+++\n", "not valid TOML at line 3 (key workspace)"},
		{"factory missing", "+++\ntype = \"workspace-setup\"\n+++\n", "factory: is required"},
		{"factory a string", "+++\ntype = \"workspace-setup\"\nfactory = \"https://github.com/example/factory\"\n+++\n", "front matter: factory: a value of the wrong type"},
		{"factory without origin", "+++\ntype = \"workspace-setup\"\n[factory]\nname = \"factory\"\n+++\n", "factory.origin: is required"},
		{"factory without name", "+++\ntype = \"workspace-setup\"\n[factory]\norigin = \"https://github.com/example/factory\"\n+++\n", "factory.name: is required"},
		{"factory origin not a url", "+++\ntype = \"workspace-setup\"\n[factory]\nname = \"factory\"\norigin = \"not a url\"\n+++\n", "factory.origin: is not a plain"},
		{"type missing", "+++\n" + factory + "+++\n", "type: is required"},
		{"type other", "+++\ntype = \"other\"\n" + factory + "+++\n", "type: is \"other\""},
		{"unknown key", "+++\ntype = \"workspace-setup\"\nowner = \"x\"\n" + factory + "+++\n", "unknown key owner"},
		{"unknown factory key", head + "owner = \"x\"\n+++\n", "unknown key factory.owner"},
		{"registry key in a repo", repo("name = \"alpha\"\norigin = \"https://github.com/example/a\"\ntier = \"x\"\n"), "repos[0].tier: is not a checklist key"},
		{"repos a list of names", "+++\ntype = \"workspace-setup\"\nrepos = [\"alpha\"]\n" + factory + "+++\n", "front matter: repos: a value of the wrong type"},
		{"bad repo name", repo("name = \"Bad Name\"\norigin = \"https://github.com/example/a\"\n"), "repos[0].name"},
		{"repo without origin", repo("name = \"alpha\"\n"), "repos[0].origin: is required"},
		{"self repo", repo("name = \"self\"\norigin = \"https://github.com/example/a\"\n"), "repos[0].name: self"},
		{"repeated repo", head + "[[repos]]\nname = \"alpha\"\norigin = \"https://github.com/example/a\"\n[[repos]]\nname = \"alpha\"\norigin = \"https://github.com/example/a\"\n+++\n", "repos[1].name: alpha is repeated"},
		{"tool without check", head + "[[tools]]\nname = \"git\"\n+++\n", "tools[0].check: is required"},
		{"tool without name", head + "[[tools]]\ncheck = \"true\"\n+++\n", "tools[0].name: is required"},
		{"repeated tool", head + "[[tools]]\nname = \"git\"\ncheck = \"true\"\n[[tools]]\nname = \"git\"\ncheck = \"true\"\n+++\n", "tools: name \"git\" is repeated"},
		{"unsafe workspace", "+++\ntype = \"workspace-setup\"\nworkspace = \"a\\u0007b\"\n" + factory + "+++\n", "workspace:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil {
				t.Fatal("parsed")
			}
			if !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "front matter: ") {
				t.Errorf("error %q lacks %q", err, tc.want)
			}
		})
	}
}

func TestParseListsEveryProblem(t *testing.T) {
	_, err := Parse([]byte("+++\ntype = \"other\"\n[[tools]]\nname = \"git\"\n+++\n"))
	if err == nil {
		t.Fatal("parsed")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 problems, got %q", err)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "front matter: ") {
			t.Errorf("line %q", l)
		}
	}
}
