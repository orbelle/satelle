package cli

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/reporeg"
)

func writeTaggedRepos(t *testing.T, dir string, tags map[string]string) {
	t.Helper()
	var b strings.Builder
	for _, n := range []string{"api", "bad", "ops", "ops2", "web"} {
		tag, ok := tags[n]
		if !ok {
			continue
		}
		b.WriteString("[repos." + n + "]\norigin = \"https://github.com/o/" + n + "\"\n")
		if tag != "" {
			b.WriteString("tags = " + tag + "\n")
		}
	}
	writeFile(t, filepath.Join(dir, ".satelle", reporeg.TrackedFile), b.String())
}

func listIDs(t *testing.T, args ...string) []string {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(must(t, append([]string{"story", "list", "--json"}, args...)...)), &rows); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r["id"].(string))
	}
	return ids
}

func TestRepoTagsValidated(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeTaggedRepos(t, dir, map[string]string{"api": `["backend", "infra-2"]`})
	must(t, "validate")
	for tag, want := range map[string]string{`["Back_end"]`: "repos.api: tags[0] is not lower-case letters, digits and dashes", `["ok", ""]`: "repos.api: tags[1] is empty"} {
		writeTaggedRepos(t, dir, map[string]string{"api": tag})
		out, err := run(t, "", "validate")
		if err == nil || !strings.Contains(out+err.Error(), want) || strings.Contains(out+err.Error(), "Back_end") {
			t.Errorf("validate with tags %s: %v\n%s", tag, err, out)
		}
	}
}

func TestRepoAddKeepsTags(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	writeTaggedRepos(t, dir, map[string]string{"api": `["backend"]`})
	must(t, "repo", "add", "web", "--origin", "https://github.com/o/web", "--path", checkoutWith(t, "https://github.com/o/web"), "--session", "s-1")
	if got := readFileString(t, filepath.Join(dir, ".satelle", reporeg.TrackedFile)); !strings.Contains(got, `tags = ["backend"]`) {
		t.Errorf("repo add dropped the tags of api:\n%s", got)
	}
}

func TestRepoListCarriesTags(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeTaggedRepos(t, dir, map[string]string{"api": `["backend", "infra"]`, "web": "", "bad": `["Bad"]`})
	rows := repoList(t)
	if got := rows["api"].Tracked.Tags; !reflect.DeepEqual(got, []string{"backend", "infra"}) {
		t.Errorf("api tags = %v", got)
	}
	for _, n := range []string{"web", "bad", "self"} {
		if got := rows[n].Tracked.Tags; got == nil || len(got) != 0 {
			t.Errorf("%s tags = %#v, want an empty list", n, got)
		}
	}
	raw := must(t, "repo", "list", "--json")
	if !strings.Contains(raw, `"tags": []`) || strings.Contains(raw, "Bad") || strings.Contains(raw, "null") {
		t.Errorf("repo list --json:\n%s", raw)
	}
	if text := must(t, "repo", "list"); !strings.Contains(text, "TAGS") || !strings.Contains(text, "backend,infra") {
		t.Errorf("repo list:\n%s", text)
	}
}

func TestStoryListAndBoardByRepoTag(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeTaggedRepos(t, dir, map[string]string{"api": `["backend"]`, "web": `["frontend"]`})
	api := createID(t, "story", "create", "--title", "a", "--repo", "api")
	createID(t, "story", "create", "--title", "w", "--repo", "web")
	createID(t, "story", "create", "--title", "s")
	if got := listIDs(t, "--repo-tag", "backend"); !reflect.DeepEqual(got, []string{api}) {
		t.Errorf("story list --repo-tag backend = %v, want [%s]", got, api)
	}
	if got := listIDs(t); len(got) != 3 {
		t.Errorf("story list = %v, want three stories", got)
	}
	var board struct {
		Columns []struct {
			Stories []map[string]any `json:"stories"`
		} `json:"columns"`
	}
	if err := json.Unmarshal([]byte(must(t, "story", "board", "--repo-tag", "backend", "--json")), &board); err != nil {
		t.Fatal(err)
	}
	var onBoard []string
	for _, c := range board.Columns {
		for _, s := range c.Stories {
			onBoard = append(onBoard, s["id"].(string))
		}
	}
	if !reflect.DeepEqual(onBoard, []string{api}) {
		t.Errorf("story board --repo-tag backend = %v, want [%s]", onBoard, api)
	}
	out, err := run(t, "", "story", "list", "--repo-tag", "nope")
	if err == nil || !strings.Contains(out+err.Error(), "known tags: backend, frontend") {
		t.Errorf("story list --repo-tag nope: %v\n%s", err, out)
	}
	out, err = run(t, "", "story", "board", "--repo-tag", "x\x1by")
	if err == nil || !strings.Contains(out+err.Error(), "is not lower-case letters, digits and dashes") || strings.Contains(out+err.Error(), "\x1b") {
		t.Errorf("story board --repo-tag with a control character: %v\n%q", err, out)
	}
}

func TestStoryCreateByRepoTag(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeTaggedRepos(t, dir, map[string]string{"api": `["backend"]`, "ops": `["infra"]`})
	id := createID(t, "story", "create", "--title", "a", "--repo-tag", "infra")
	if m := itemJSON(t, "story", id); m["repo"] != "ops" {
		t.Fatalf("story create --repo-tag infra recorded repo %v, want ops", m["repo"])
	}
	writeTaggedRepos(t, dir, map[string]string{"api": `["backend"]`, "ops": `["infra"]`, "ops2": `["infra"]`})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--repo-tag", "infra"}, "several registered repositories: ops, ops2"},
		{[]string{"--repo-tag", "nope"}, "known tags: backend, infra"},
		{[]string{"--repo", "ops", "--repo-tag", "infra"}, "not both"},
	} {
		out, err := run(t, "", append([]string{"story", "create", "--title", "x"}, c.args...)...)
		if err == nil || !strings.Contains(out+err.Error(), c.want) {
			t.Errorf("story create %v: %v\n%s", c.args, err, out)
		}
	}
	if got := listIDs(t); !reflect.DeepEqual(got, []string{id}) {
		t.Errorf("a refused create wrote an item: %v", got)
	}
}
