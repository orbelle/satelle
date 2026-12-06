package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/mirror"
)

func TestStoryRowMarksAnUnresolvedWorkflow(t *testing.T) {
	snap := fixtureSnapshot()
	t0 := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	story := func(id, workflow, status, repo string) json.RawMessage {
		return raw(mirror.Item{ID: id, Kind: "story", Title: id, Status: status, Workflow: workflow, Repo: repo, CreatedAt: t0, UpdatedAt: t0})
	}
	part := mirror.Workflow{Name: "x/infra", Part: "x", States: []mirror.WorkflowState{{Name: "intake", Start: true}}}
	snap.Docs = append(snap.Docs, raw(mirror.Doc{Kind: mirror.DocKindWorkflows, Name: "x/infra", Body: "name = \"x/infra\"", Workflow: &part}))
	snap.Stories = append(snap.Stories,
		story("sto_gone", "gone", "beta", ""),
		story("sto_part", "x/infra", "intake", "y"),
		story("sto_odd", "flow", "nowhere", ""),
	)
	srv := mirrorWith(t, snap)
	for _, path := range []string{"/r/proj/fragment/stories", "/r/proj/"} {
		body := httpGetBody(t, srv.URL+path)
		for id, wf := range map[string]string{"sto_gone": "gone", "sto_part": "x/infra"} {
			row := rowHTML(t, body, "story", id)
			for _, want := range []string{`data-unresolved="1"`, `badge st-unresolved`, `<span class="unresolved-mark"`, "workflow unresolved: " + wf} {
				if !strings.Contains(row, want) {
					t.Errorf("%s: %s row lacks %q: %s", path, id, want, row)
				}
			}
			if strings.Contains(row, "data-terminal") {
				t.Errorf("%s: %s is marked terminal, though its workflow is unknown: %s", path, id, row)
			}
		}
		odd := rowHTML(t, body, "story", "sto_odd")
		if strings.Contains(odd, "data-unresolved") || strings.Contains(odd, "unresolved-mark") {
			t.Errorf("%s: a resolved workflow with an unknown state is marked unresolved: %s", path, odd)
		}
		live := rowHTML(t, body, "story", "sto_1")
		if strings.Contains(live, "data-unresolved") {
			t.Errorf("%s: a resolved story is marked unresolved: %s", path, live)
		}
	}
}

func TestActiveFilterLeavesOutUnresolved(t *testing.T) {
	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if !strings.Contains(src, `row.dataset.unresolved === "1"`) {
		t.Fatal(`app.js's rowMatches does not read row.dataset.unresolved === "1"`)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the filter's row match is checked only by the line above")
	}
	rows := map[string]map[string]string{
		"sto_live": {"status": "beta"},
		"sto_gone": {"status": "beta", "unresolved": "1"},
		"sto_done": {"status": "done", "terminal": "1"},
	}
	data, _ := json.Marshal(rows)
	prog := "var FILTER_KEYS = { status: 1, workflow: 1, assignee: 1, category: 1, tags: 1, tag: 1, kind: 1, task: 1, engaged: 1 };\n" +
		"var TAG_FACETS = {};\n" + jsFunc(t, src, "parseQuery") + jsFunc(t, src, "panelReached") + jsFunc(t, src, "rowMatches") +
		"var rows = " + string(data) + ";\n" +
		"var match = function (q) { var p = parseQuery(q); return Object.keys(rows).filter(function (id) {\n" +
		"  var r = { dataset: rows[id], getAttribute: function () { return null; } }; return rowMatches(r, p); }).sort(); };\n" +
		"console.log(JSON.stringify({ active: match(\"\"), ordered: match(\"order:updated\"), all: match(\"status:all\"), beta: match(\"status:beta\") }));\n"
	f := filepath.Join(t.TempDir(), "unresolved.js")
	if err := os.WriteFile(f, []byte(prog), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got map[string][]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("node output %q: %v", out, err)
	}
	for name, want := range map[string][]string{
		"active":  {"sto_live"},
		"ordered": {"sto_live"},
		"all":     {"sto_done", "sto_gone", "sto_live"},
		"beta":    {"sto_gone", "sto_live"},
	} {
		if !slices.Equal(got[name], want) {
			t.Errorf("%s lists %v, want %v", name, got[name], want)
		}
	}
}

func TestUnresolvedIsTheBoardWord(t *testing.T) {
	if c := stateClass(nil, "beta"); c != kernel.BoardUnresolved {
		t.Errorf("stateClass(nil) = %q, want %q", c, kernel.BoardUnresolved)
	}
	w := &mirror.Workflow{Name: "flow", States: []mirror.WorkflowState{{Name: "alpha", Start: true}}}
	if c := stateClass(w, "missing"); c != "" {
		t.Errorf("a resolved workflow's unknown state classes as %q, want none", c)
	}
}
