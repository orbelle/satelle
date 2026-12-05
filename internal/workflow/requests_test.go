package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeClass(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name+".toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRequestClasses(t *testing.T) {
	dir := t.TempDir()
	if cs, err := LoadRequestClasses(filepath.Join(dir, "missing")); err != nil || len(cs) != 0 {
		t.Fatalf("a missing directory: %v %v", cs, err)
	}
	writeClass(t, dir, "decision", "title = \"Decision\"\n[roles]\nops = [\"ada@example.com\"]\n")
	cs, err := LoadRequestClasses(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := cs["decision"]
	if c == nil || c.Title != "Decision" || len(c.Validate()) != 0 || c.Members("ops")[0] != "ada@example.com" {
		t.Fatalf("class %+v", c)
	}
	writeClass(t, dir, "bad", "title = \"x\"\nunknown = 1\n")
	if cs, err := LoadRequestClasses(dir); err == nil || cs["decision"] == nil {
		t.Errorf("an unknown key: %v (the other class must still load)", err)
	}
}

func TestRequestClassValidate(t *testing.T) {
	for body, want := range map[string]string{
		"title = \"\"\n":                           "title is required",
		"title = \"x\"\n[roles]\nops = []\n":       "ops has no members",
		"title = \"x\"\n[roles]\nops = [\"\"]\n":   "ops has an empty member",
		"title = \"x\"\n[roles]\n\"\" = [\"a\"]\n": "empty role name",
	} {
		dir := t.TempDir()
		writeClass(t, dir, "c", body)
		c, err := ParseRequestClass(filepath.Join(dir, "c.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if errs := c.Validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%q: %v, want %q", body, errs, want)
		}
	}
	dir := t.TempDir()
	writeClass(t, dir, "Bad_Name", "title = \"x\"\n")
	c, _ := ParseRequestClass(filepath.Join(dir, "Bad_Name.toml"))
	if errs := c.Validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "lower-case") {
		t.Errorf("a bad name: %v", errs)
	}
}

func TestRequestClassAddressee(t *testing.T) {
	c := &RequestClass{Name: "decision", Roles: map[string][]string{"ops": {"ada@example.com"}}}
	if a, err := c.Addressee([]string{"ada@example.com"}, ""); err != nil || a.Identities()[0] != "ada@example.com" {
		t.Errorf("identities: %v %v", a, err)
	}
	if a, err := c.Addressee(nil, "ops"); err != nil || a.Role() != "ops" {
		t.Errorf("role: %v %v", a, err)
	}
	for _, bad := range []struct {
		to   []string
		role string
		want string
	}{
		{[]string{"a"}, "ops", "not both"},
		{nil, "", "needs an addressee"},
		{nil, "nope", "declared roles: ops"},
		{[]string{" "}, "", "empty"},
	} {
		if _, err := c.Addressee(bad.to, bad.role); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%v %q: %v, want %q", bad.to, bad.role, err, bad.want)
		}
	}
}

func TestRequestClassProofAndAnswer(t *testing.T) {
	dir := t.TempDir()
	writeClass(t, dir, "strict", "title = \"Strict\"\nproof = \"terminal\"\nanswer = \"text\"\n")
	writeClass(t, dir, "plain", "title = \"Plain\"\n")
	cs, err := LoadRequestClasses(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c := cs["strict"]; c.ProofKind() != ProofTerminal || c.AnswerKind() != AnswerText || len(c.Validate()) != 0 {
		t.Errorf("strict: %s %s %v", c.ProofKind(), c.AnswerKind(), c.Validate())
	}
	if c := cs["plain"]; c.ProofKind() != ProofUnverified || c.AnswerKind() != AnswerOption || len(c.Validate()) != 0 {
		t.Errorf("plain: %s %s %v", c.ProofKind(), c.AnswerKind(), c.Validate())
	}
	for body, want := range map[string]string{
		"title = \"x\"\nproof = \"sso\"\n":   "proofs: terminal, unverified",
		"title = \"x\"\nanswer = \"vote\"\n": "answers: option, text",
	} {
		writeClass(t, dir, "odd", body)
		c, err := ParseRequestClass(filepath.Join(dir, "odd.toml"))
		if err != nil {
			t.Fatal(err)
		}
		errs := c.Validate()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%q: %v, want one error naming %q", body, errs, want)
		}
	}
}

func TestRequestClassActShape(t *testing.T) {
	for body, want := range map[string]string{
		"title = \"x\"\n[act]\nscript = \"../x.sh\"\n":                         "is not a path under .satelle",
		"title = \"x\"\n[act]\nscript = \"/abs.sh\"\n":                         "is not a path under .satelle",
		"title = \"x\"\n[act]\nscript = \"\"\n":                                "script is required",
		"title = \"x\"\n[act]\nscript = \"s.sh\"\nparams = [\"pr\", \"pr\"]\n": "names \"pr\" twice",
		"title = \"x\"\n[act]\nscript = \"s.sh\"\nparams = [\"Pr Number\"]\n":  "lower-case",
	} {
		dir := t.TempDir()
		writeClass(t, dir, "c", body)
		c, err := ParseRequestClass(filepath.Join(dir, "c.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if errs := c.Validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%q: %v, want %q", body, errs, want)
		}
	}
	dir := t.TempDir()
	writeClass(t, dir, "c", "title = \"x\"\n[act]\nscript = \"scripts/pr-vote.sh\"\nparams = [\"pr\", \"vote\"]\n")
	c, err := ParseRequestClass(filepath.Join(dir, "c.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Validate(); len(errs) != 0 || !c.DeclaresAct() || c.Act.Script != "scripts/pr-vote.sh" {
		t.Errorf("a valid act: %+v %v", c.Act, errs)
	}
}

func TestRequestClassAccept(t *testing.T) {
	dir := t.TempDir()
	writeClass(t, dir, "agents", "title = \"Agents\"\naccept = [\"relayed\", \"independent\"]\n")
	c, err := ParseRequestClass(filepath.Join(dir, "agents.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Validate(); len(errs) != 0 {
		t.Errorf("a valid accept: %v", errs)
	}
	if got := c.AcceptedKinds(); strings.Join(got, ",") != "relayed,independent" {
		t.Errorf("AcceptedKinds %v", got)
	}
	writeClass(t, dir, "plain", "title = \"Plain\"\n")
	if c, _ := ParseRequestClass(filepath.Join(dir, "plain.toml")); strings.Join(c.AcceptedKinds(), ",") != "person" {
		t.Errorf("no accept key gives %v, want person", c.AcceptedKinds())
	}
	for _, body := range []string{"accept = [\"bot\"]", "accept = []", "accept = [\"person\", \"person\"]"} {
		writeClass(t, dir, "odd", "title = \"Odd\"\n"+body+"\n")
		c, err := ParseRequestClass(filepath.Join(dir, "odd.toml"))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		errs := c.Validate()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), c.File) || !strings.Contains(errs[0].Error(), "person, relayed, independent") {
			t.Errorf("%s: %v", body, errs)
		}
	}
}
