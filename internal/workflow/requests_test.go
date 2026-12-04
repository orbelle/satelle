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
