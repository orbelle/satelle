package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/item"
)

func listedIDs(t *testing.T, args ...string) []string {
	t.Helper()
	var rows []struct {
		ID      string        `json:"id"`
		Authors []item.Author `json:"authors"`
	}
	if err := json.Unmarshal([]byte(must(t, append(append([]string{"story", "list"}, args...), "--json")...)), &rows); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	return ids
}

func compactJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func sorted(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

func TestStoryJSONCarriesAuthors(t *testing.T) {
	isolate(t)
	must(t, "init")
	before := createID(t, "story", "create", "--title", "before login", "--criteria", "c")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	id := createID(t, "story", "create", "--title", "authored", "--criteria", "c")
	t.Setenv(config.WorkerEnv, "performer")
	must(t, "story", "set", id, "--title", "authored again")
	t.Setenv(config.WorkerEnv, "")

	want := []item.Author{{Principal: "usr_1", Identity: "ada@example.com", Harnesses: []string{}, Roles: []string{"performer", "session"}}}
	var got struct {
		Authors []item.Author `json:"authors"`
	}
	if err := json.Unmarshal([]byte(must(t, "story", "get", id, "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Authors, want) {
		t.Fatalf("story get authors %+v, want %+v", got.Authors, want)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "story", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	byID := map[string]string{}
	for _, r := range rows {
		var rid string
		json.Unmarshal(r["id"], &rid)
		byID[rid] = compactJSON(t, r["authors"])
	}
	wantRaw, _ := json.Marshal(want)
	if byID[id] != string(wantRaw) {
		t.Fatalf("story list authors %s, want %s", byID[id], wantRaw)
	}
	if byID[before] != "[]" {
		t.Fatalf("story before login authors %s, want []", byID[before])
	}
	var old map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "story", "get", before, "--json")), &old); err != nil {
		t.Fatal(err)
	}
	if compactJSON(t, old["authors"]) != "[]" {
		t.Fatalf("story get before login authors %s, want []", old["authors"])
	}
	if text := must(t, "story", "get", id); !strings.Contains(text, "authors    ada@example.com (usr_1) as performer, session") {
		t.Fatalf("story get text lacks the author line:\n%s", text)
	}
}

func TestStoryListAndBoardMine(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeFile(t, filepath.Join(dir, ".satelle", "workflows", "phased.toml"), boardFlow)
	must(t, "validate")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	a := createID(t, "story", "create", "--title", "A", "--workflow", "phased")
	b := createID(t, "story", "create", "--title", "B", "--workflow", "phased", "--tag", "x")
	for _, step := range []string{"making", "checking", "shipped"} {
		must(t, "story", "set", a, "--status", step)
	}
	must(t, "story", "set", b, "--status", "making")
	signInWithPrincipal(t, "bob@example.com", "Bob", "usr_2")
	c := createID(t, "story", "create", "--title", "C", "--workflow", "phased")
	must(t, "story", "set", a, "--category", "touched")

	if got := listedIDs(t, "--mine"); !reflect.DeepEqual(got, sorted(a, c)) {
		t.Fatalf("usr_2 --mine %v, want %v", got, sorted(a, c))
	}
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"--mine"}, sorted(a, b)},
		{[]string{"--mine", "--status", "making"}, []string{b}},
		{[]string{"--mine", "--tag", "x"}, []string{b}},
		{[]string{"--mine", "--open"}, []string{b}},
		{nil, sorted(a, b, c)},
	} {
		if got := listedIDs(t, tc.args...); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("story list %v = %v, want %v", tc.args, got, tc.want)
		}
	}
	boardIDs := func(args ...string) []string {
		_, at, _ := readBoard(t, args...)
		ids := []string{}
		for id := range at {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		return ids
	}
	if got := boardIDs("--mine"); !reflect.DeepEqual(got, sorted(a, b)) {
		t.Errorf("story board --mine %v, want %v", got, sorted(a, b))
	}
	if got := boardIDs("--mine", "--open"); !reflect.DeepEqual(got, []string{b}) {
		t.Errorf("story board --mine --open %v, want [%s]", got, b)
	}
}

func TestMineRefusesWithoutALogin(t *testing.T) {
	isolate(t)
	must(t, "init")
	createID(t, "story", "create", "--title", "t", "--criteria", "c")
	refused := func(label string) {
		t.Helper()
		for _, args := range [][]string{{"story", "list", "--mine"}, {"story", "board", "--mine"}} {
			out, err := run(t, "", args...)
			if err == nil || !strings.Contains(err.Error(), "--mine needs a satelle login") {
				t.Errorf("%s: satelle %s = %v\n%s", label, strings.Join(args, " "), err, out)
			}
		}
	}
	refused("no credential")
	if got := listedIDs(t); len(got) != 1 {
		t.Fatalf("story list without --mine %v", got)
	}
	signInAs(t, "ada@example.com", "Ada")
	refused("credential without principal")
}
