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

const boardFlowSecond = `name = "second"
[states.idea]
start = true
[states.review]
[states.checking]
[states.drafting]
[states.shipped]
terminal = true
[[transition]]
from = ["idea"]
to = "review"
[[transition]]
from = ["review"]
to = "checking"
[[transition]]
from = ["checking"]
to = "drafting"
[[transition]]
from = ["drafting"]
to = "shipped"
`

func TestStoryBoardOrdersSeveralWorkflowsStartFirstTerminalLast(t *testing.T) {
	ids := boardSetup(t, "")
	writeFile(t, filepath.Join(".satelle", "workflows", "second.toml"), boardFlowSecond)
	must(t, "validate")
	second := map[string]string{}
	for at, steps := range map[string][]string{"review": {"review"}, "drafting": {"review", "checking", "drafting"}} {
		id := createID(t, "story", "create", "--title", "second at "+at, "--workflow", "second")
		for _, step := range steps {
			must(t, "story", "set", id, "--status", step)
		}
		second[at] = id
	}
	names, at, _ := readBoard(t)
	want := []string{"idea", "making", "checking", "review", "drafting", "shipped"}
	if !slices.Equal(names, want) {
		t.Fatalf("columns = %v, want start first, each workflow's declared order with a shared state at its earliest position, terminal last: %v", names, want)
	}
	for state, id := range ids {
		if at[id] != state {
			t.Errorf("story %s in column %q, want %q", id, at[id], state)
		}
	}
	for state, id := range second {
		if at[id] != state {
			t.Errorf("story %s in column %q, want %q", id, at[id], state)
		}
	}
}

func TestHelpStatesTheBoardOrderWithoutPhases(t *testing.T) {
	isolate(t)
	const rule = "the start states first, then the states in the order each workflow declares them, a state shared by several workflows at its earliest position, and the terminal states last"
	for _, args := range [][]string{
		{"story", "board", "--help"}, {"herdr", "--help"}, {"herdr", "install", "--help"},
		{"help", "configuration"}, {"help", "agents"},
	} {
		out := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(must(t, args...), "`", "")), " "))
		if !strings.Contains(out, rule) {
			t.Errorf("%v does not state %q", args, rule)
		}
		if strings.Contains(out, "main path from the start state") {
			t.Errorf("%v still states the main path from the start state", args)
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

func TestHelpPlacesAnUnresolvedWorkflowInItsOwnColumn(t *testing.T) {
	isolate(t)
	const rule = "an item whose workflow does not resolve sits in a last column named unresolved, whatever its status, in place of the column named by its status, and its row shows its workflow."
	const refusal = "[board] phases refuses a phase named unresolved, as it refuses other"
	for _, args := range [][]string{
		{"story", "board", "--help"}, {"herdr", "--help"}, {"herdr", "install", "--help"},
		{"help", "workflows"}, {"help", "configuration"}, {"help", "agents"},
	} {
		out := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(must(t, args...), "`", "")), " "))
		for _, want := range []string{rule, refusal} {
			if !strings.Contains(out, want) {
				t.Errorf("%v does not state %q", args, want)
			}
		}
		if strings.Contains(out, "in the column named by its status when the board has one") {
			t.Errorf("%v still places an unresolved workflow by its status", args)
		}
	}
}

func TestStoryBoardPutsAnUnresolvedWorkflowInItsOwnColumn(t *testing.T) {
	ids := boardSetup(t, `["think", "make", "ship"]`)
	gone := filepath.Join(".satelle", "workflows", "gone.toml")
	writeFile(t, gone, strings.Replace(boardFlow, `name = "phased"`, `name = "gone"`, 1))
	must(t, "validate")
	id := createID(t, "story", "create", "--title", "story of a gone workflow", "--workflow", "gone")
	must(t, "story", "set", id, "--status", "making")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	names, at, rows := readBoard(t)
	if want := []string{"think", "make", "ship", "other", "unresolved"}; !slices.Equal(names, want) {
		t.Fatalf("columns = %v, want %v", names, want)
	}
	if at[id] != "unresolved" {
		t.Errorf("story of a gone workflow in column %q, want unresolved", at[id])
	}
	if at[ids["making"]] != "make" {
		t.Errorf("story at making in column %q, want make", at[ids["making"]])
	}
	if wf, _ := rows[id]["workflow"].(string); wf != "gone" {
		t.Errorf("unresolved row workflow = %q, want gone", wf)
	}
	text := must(t, "story", "board")
	headers := []string{}
	var line string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasSuffix(l, ")") && !strings.HasPrefix(l, "sto_") {
			headers = append(headers, l)
		}
		if strings.HasPrefix(l, id) {
			line = l
		}
	}
	if len(headers) == 0 || headers[len(headers)-1] != "unresolved (1)" {
		t.Errorf("board headers = %q, want unresolved (1) last", headers)
	}
	if !strings.Contains(line, "workflow:gone") {
		t.Errorf("board line %q does not show workflow:gone", line)
	}
	for _, l := range strings.Split(must(t, "story", "list"), "\n") {
		if strings.Contains(l, "workflow:") {
			t.Errorf("story list line %q shows a workflow, want story list unchanged", l)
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
			if _, ok := row["unresolved"]; ok {
				t.Errorf("%s: story at %s carries unresolved while its workflow resolves", label, state)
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

func TestFinishedStoryStaysFinishedWhenItsWorkflowGoes(t *testing.T) {
	ids := boardSetup(t, "")
	shipped := createID(t, "story", "create", "--title", "story at shipped", "--workflow", "phased")
	for _, step := range []string{"making", "checking", "shipped"} {
		must(t, "story", "set", shipped, "--status", step)
	}
	checking := ids["checking"]
	_, beforeAt, _ := readBoard(t)

	var moves []struct {
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(must(t, "ledger", "list", shipped, "--kind", "item.transitioned", "--json")), &moves); err != nil || len(moves) == 0 {
		t.Fatalf("item.transitioned of the shipped story: %v %v", moves, err)
	}
	if last := moves[len(moves)-1].Payload; last["to"] != "shipped" || last["terminal"] != true {
		t.Fatalf("the move to shipped recorded %v, want terminal true", last)
	}

	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, ".satelle", "workflows", "phased.toml")); err != nil {
		t.Fatal(err)
	}

	listed := func(args ...string) map[string]map[string]any {
		t.Helper()
		var rows []map[string]any
		if err := json.Unmarshal([]byte(must(t, append([]string{"story", "list", "--json"}, args...)...)), &rows); err != nil {
			t.Fatal(err)
		}
		byID := map[string]map[string]any{}
		for _, r := range rows {
			id, _ := r["id"].(string)
			byID[id] = r
		}
		return byID
	}
	open := listed("--open")
	if _, ok := open[shipped]; ok {
		t.Errorf("story list --open lists the shipped story after its workflow went")
	}
	if _, ok := open[checking]; ok {
		t.Errorf("story list --open lists the story at checking after its workflow went")
	}
	_, openAt, _ := readBoard(t, "--open")
	if _, ok := openAt[shipped]; ok {
		t.Errorf("story board --open lists the shipped story after its workflow went")
	}
	if _, ok := openAt[checking]; ok {
		t.Errorf("story board --open lists the story at checking after its workflow went")
	}
	all := listed()
	if row := all[shipped]; row == nil || row["terminal"] != true {
		t.Errorf("story list --json row of the shipped story = %v, want terminal true", row)
	}
	if row := all[checking]; row == nil || row["terminal"] != nil {
		t.Errorf("story list --json row of the story at checking = %v, want no terminal", row)
	}
	_, at, _ := readBoard(t)
	if beforeAt[shipped] == "" || at[shipped] != "unresolved" {
		t.Errorf("story board placed the shipped story at %q, before at %q, want unresolved", at[shipped], beforeAt[shipped])
	}
}

func TestHelpStatesTheRecordedTerminalMark(t *testing.T) {
	isolate(t)
	const rule = "a story whose workflow does not resolve keeps the terminal mark its last transition recorded"
	for _, args := range [][]string{{"help", "workflows"}, {"story", "board", "--help"}} {
		out := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(must(t, args...), "`", "")), " "))
		if !strings.Contains(out, rule) {
			t.Errorf("%v does not state %q", args, rule)
		}
	}
}

func TestOpenLeavesOutAnUnresolvedWorkflow(t *testing.T) {
	ids := boardSetup(t, "")
	shipped := createID(t, "story", "create", "--title", "story at shipped", "--workflow", "phased")
	for _, step := range []string{"making", "checking", "shipped"} {
		must(t, "story", "set", shipped, "--status", step)
	}
	ids["shipped"] = shipped
	task := createID(t, "task", "create", "--title", "task at making", "--workflow", "phased")
	must(t, "task", "set", task, "--status", "making")

	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".satelle", "workflows", "kept.toml"), strings.Replace(boardFlow, `name = "phased"`, `name = "kept"`, 1))
	kept := createID(t, "story", "create", "--title", "story kept", "--workflow", "kept")
	must(t, "story", "set", kept, "--status", "making")
	if err := os.Remove(filepath.Join(dir, ".satelle", "workflows", "phased.toml")); err != nil {
		t.Fatal(err)
	}

	listed := func(kind string, args ...string) map[string]map[string]any {
		t.Helper()
		var rows []map[string]any
		if err := json.Unmarshal([]byte(must(t, append([]string{kind, "list", "--json"}, args...)...)), &rows); err != nil {
			t.Fatal(err)
		}
		byID := map[string]map[string]any{}
		for _, r := range rows {
			id, _ := r["id"].(string)
			byID[id] = r
		}
		return byID
	}

	open := listed("story", "--open")
	_, openAt, _ := readBoard(t, "--open")
	for state, id := range ids {
		if _, ok := open[id]; ok {
			t.Errorf("story list --open lists the story at %s, whose workflow does not resolve", state)
		}
		if _, ok := openAt[id]; ok {
			t.Errorf("story board --open lists the story at %s, whose workflow does not resolve", state)
		}
	}
	if _, ok := listed("task", "--open")[task]; ok {
		t.Errorf("task list --open lists the task whose workflow does not resolve")
	}
	if row, ok := open[kept]; !ok {
		t.Errorf("story list --open leaves out the story whose workflow resolves")
	} else if _, has := row["unresolved"]; has {
		t.Errorf("story list --json row of the story whose workflow resolves carries unresolved: %v", row)
	}
	if _, ok := openAt[kept]; !ok {
		t.Errorf("story board --open leaves out the story whose workflow resolves")
	}
	openNames, _, _ := readBoard(t, "--open")
	if slices.Contains(openNames, "unresolved") {
		t.Errorf("story board --json --open columns = %v, want no unresolved column", openNames)
	}
	if text := must(t, "story", "board", "--open"); strings.Contains(text, "unresolved (") {
		t.Errorf("story board --open prints an unresolved column:\n%s", text)
	}

	all := listed("story")
	_, at, rows := readBoard(t)
	for state, id := range ids {
		if _, ok := all[id]; !ok {
			t.Errorf("story list leaves out the story at %s without --open", state)
		}
		if at[id] != "unresolved" {
			t.Errorf("story board placed the story at %s in %q, want unresolved", state, at[id])
		}
		if rows[id]["unresolved"] != true {
			t.Errorf("story board --json row of the story at %s = %v, want unresolved true", state, rows[id])
		}
	}
	if row, ok := listed("task")[task]; !ok || row["unresolved"] != true {
		t.Errorf("task list --json row of the task = %v, want listed with unresolved true", row)
	}
}

func TestOpenFlagHelpLeavesOutAnUnresolvedWorkflow(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"story", "list", "--help"}, {"task", "list", "--help"}, {"story", "board", "--help"}} {
		out := strings.ToLower(strings.Join(strings.Fields(must(t, args...)), " "))
		if !strings.Contains(out, "leaves out an item whose workflow does not resolve, which is listed only under all") {
			t.Errorf("%v --open help does not leave out an item whose workflow does not resolve", args)
		}
		if strings.Contains(out, "not left terminal by their last transition") {
			t.Errorf("%v --open help still keeps an unresolved item not left terminal", args)
		}
	}
}

func boardJSON(t *testing.T, args ...string) (cols string, mark string) {
	t.Helper()
	var b struct {
		Columns json.RawMessage `json:"columns"`
		Mark    *string         `json:"mark"`
	}
	if err := json.Unmarshal([]byte(must(t, append([]string{"story", "board", "--json"}, args...)...)), &b); err != nil {
		t.Fatal(err)
	}
	if b.Mark == nil {
		t.Fatalf("story board --json %v prints no mark", args)
	}
	return string(b.Columns), *b.Mark
}

func TestStoryBoardWaitPrintsTheRows(t *testing.T) {
	ids := boardSetup(t, "")
	_, old := boardJSON(t, "--open")
	if old == "" {
		t.Fatal("story board --json printed an empty mark for a runtime with a ledger")
	}
	must(t, "story", "set", ids["checking"], "--status", "shipped")
	waited, mark := boardJSON(t, "--open", "--wait", old)
	fresh, now := boardJSON(t, "--open")
	if waited != fresh {
		t.Errorf("story board --json --open --wait printed\n%s\nwant the rows a fresh read prints\n%s", waited, fresh)
	}
	if mark == old || mark != now {
		t.Errorf("--wait printed mark %q; old %q, current %q", mark, old, now)
	}
	if strings.Contains(waited, ids["checking"]) {
		t.Errorf("--open --wait still lists the shipped story %s", ids["checking"])
	}
	for _, args := range [][]string{{"story", "board", "--wait", old}, {"story", "board", "--json", "--wait", ""}} {
		if _, err := run(t, "", args...); err == nil || !strings.Contains(err.Error(), "--wait needs --json") {
			t.Errorf("satelle %v: %v; want the --wait refusal", args, err)
		}
	}
	if help := must(t, "story", "board", "--help"); !strings.Contains(help, "--wait") || !strings.Contains(help, `"mark"`) {
		t.Errorf("story board --help names neither --wait nor the mark field:\n%s", help)
	}
}
