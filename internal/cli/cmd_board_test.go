package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const boardFlow = `name = "phased"
[states.idea]
start = true
phase = "think"
[states.making]
phase = "make"
[states.checking]
[states.shipped]
terminal = true
[[transition]]
from = ["idea"]
to = "making"
[[transition]]
from = ["making"]
to = "checking"
[[transition]]
from = ["checking"]
to = "shipped"
`

type boardOut struct {
	Columns []struct {
		Name    string           `json:"name"`
		Stories []map[string]any `json:"stories"`
	} `json:"columns"`
}

func boardSetup(t *testing.T, phases string) map[string]string {
	t.Helper()
	dir := isolate(t)
	must(t, "init")
	writeFile(t, filepath.Join(dir, ".satelle", "workflows", "phased.toml"), boardFlow)
	if phases != "" {
		f, err := os.OpenFile(filepath.Join(dir, ".satelle", "satelle.toml"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("\n[board]\nphases = " + phases + "\n"); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	must(t, "validate")
	ids := map[string]string{}
	for at, steps := range map[string][]string{"idea": nil, "making": {"making"}, "checking": {"making", "checking"}} {
		id := createID(t, "story", "create", "--title", "story at "+at, "--workflow", "phased")
		for _, step := range steps {
			must(t, "story", "set", id, "--status", step)
		}
		ids[at] = id
	}
	return ids
}

func readBoard(t *testing.T, args ...string) (names []string, at map[string]string, rows map[string]map[string]any) {
	t.Helper()
	var b boardOut
	if err := json.Unmarshal([]byte(must(t, append([]string{"story", "board", "--json"}, args...)...)), &b); err != nil {
		t.Fatal(err)
	}
	at, rows = map[string]string{}, map[string]map[string]any{}
	for _, c := range b.Columns {
		names = append(names, c.Name)
		for _, s := range c.Stories {
			id, _ := s["id"].(string)
			at[id], rows[id] = c.Name, s
		}
	}
	return names, at, rows
}

func TestStoryBoardColumnsFollowPhases(t *testing.T) {
	ids := boardSetup(t, `["think", "make", "ship"]`)
	names, at, rows := readBoard(t)
	if !slices.Equal(names, []string{"think", "make", "ship", "other"}) {
		t.Fatalf("columns = %v, want [think make ship other]", names)
	}
	for state, want := range map[string]string{"idea": "think", "making": "make", "checking": "other"} {
		if got := at[ids[state]]; got != want {
			t.Errorf("story at %s in column %q, want %q", state, got, want)
		}
	}
	row := rows[ids["making"]]
	for _, k := range []string{"id", "title", "repo", "status"} {
		if _, ok := row[k]; !ok {
			t.Errorf("board row lacks %q: %v", k, row)
		}
	}
	if row["status"] != "making" || row["title"] != "story at making" || row["repo"] != "self" {
		t.Errorf("board row = %v", row)
	}
	text := must(t, "story", "board")
	if !strings.Contains(text, "think (1)") || !strings.Contains(text, "ship (0)") || !strings.Contains(text, ids["checking"]) {
		t.Errorf("board text:\n%s", text)
	}
}

func TestStoryBoardWithoutPhasesHasOneColumnPerState(t *testing.T) {
	ids := boardSetup(t, "")
	names, at, _ := readBoard(t)
	if !slices.Equal(names, []string{"idea", "making", "checking", "shipped"}) {
		t.Fatalf("columns = %v, want the phased workflow's states in order", names)
	}
	for state, id := range ids {
		if at[id] != state {
			t.Errorf("story %s in column %q, want %q", id, at[id], state)
		}
	}
}

func TestHerdrHelpDescribesTheBoard(t *testing.T) {
	isolate(t)
	out := must(t, "herdr", "--help")
	for _, want := range []string{"board", "phase", "[board] phases", "story board"} {
		if !strings.Contains(out, want) {
			t.Errorf("satelle herdr --help lacks %q", want)
		}
	}
}

func TestHelpPlacesAnUnresolvedWorkflowByStatus(t *testing.T) {
	isolate(t)
	const rule = "an item whose workflow does not resolve sits in the column named by its status when the board has one, and in other otherwise"
	for _, args := range [][]string{
		{"story", "board", "--help"}, {"herdr", "--help"}, {"herdr", "install", "--help"},
		{"help", "workflows"}, {"help", "configuration"}, {"help", "agents"},
	} {
		out := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(must(t, args...), "`", "")), " "))
		if !strings.Contains(out, rule) {
			t.Errorf("%v does not state %q", args, rule)
		}
	}
}

func TestStoryRowsCarryWorkflowFlags(t *testing.T) {
	ids := boardSetup(t, `["think", "make"]`)
	shipped := createID(t, "story", "create", "--title", "story at shipped", "--workflow", "phased")
	for _, step := range []string{"making", "checking", "shipped"} {
		must(t, "story", "set", shipped, "--status", step)
	}
	ids["shipped"] = shipped
	want := map[string][2]bool{"idea": {true, false}, "making": {false, false}, "checking": {false, false}, "shipped": {false, true}}
	check := func(label string, rows map[string]map[string]any) {
		t.Helper()
		for state, w := range want {
			row := rows[ids[state]]
			if row == nil {
				t.Errorf("%s: no row for the story at %s", label, state)
				continue
			}
			start, hasStart := row["start"]
			terminal, hasTerminal := row["terminal"]
			if (start == true) != w[0] || (terminal == true) != w[1] || hasStart != w[0] || hasTerminal != w[1] {
				t.Errorf("%s: story at %s start=%v terminal=%v, want start %v terminal %v", label, state, start, terminal, w[0], w[1])
			}
			if _, ok := row["park"]; ok {
				t.Errorf("%s: story at %s carries park", label, state)
			}
		}
	}
	_, _, board := readBoard(t)
	check("story board --json", board)
	var list []map[string]any
	if err := json.Unmarshal([]byte(must(t, "story", "list", "--json")), &list); err != nil {
		t.Fatal(err)
	}
	listed := map[string]map[string]any{}
	for _, r := range list {
		listed[r["id"].(string)] = r
	}
	check("story list --json", listed)
	if _, _, open := readBoard(t, "--open"); open[shipped] != nil || open[ids["idea"]] == nil {
		t.Errorf("story board --json --open: shipped %v, idea %v; want the terminal story left out and the start story kept", open[shipped], open[ids["idea"]])
	}
}
