package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/mirror"
)

func TestStoriesFilterReachesPanelStories(t *testing.T) {
	snap := panelSnapshot("open")
	snap.Stories[1] = raw(mirror.Item{ID: "sto_d1", Kind: "story", Title: "T sto_d1", Status: "open", Workflow: "fix", Tags: []string{"zzz"}, CreatedAt: activityT0, UpdatedAt: activityT0})
	srv := mirrorWith(t, snap)
	page := httpGetBody(t, srv.URL+"/r/proj/")

	if m := storiesTabRE.FindStringSubmatch(page); m == nil || m[1] != "1" {
		t.Fatalf("Stories tab count = %v, want 1 (panel copies are not counted)", m)
	}
	stories, drift := section(page, "stories"), section(page, "wf-drift")
	for _, id := range []string{"sto_d1", "sto_d2"} {
		copyRow, panelRow := fullRowFor(stories, id), fullRowFor(drift, id)
		if copyRow == "" || panelRow == "" {
			t.Fatalf("%s: Stories copy %q, Drift row %q", id, copyRow, panelRow)
		}
		if !strings.Contains(copyRow, `data-workflow="fix" data-panel-topic="wf-drift"`) {
			t.Errorf("%s's Stories copy is not tagged wf-drift: %s", id, copyRow)
		}
		if got := strings.Replace(copyRow, ` data-panel-topic="wf-drift"`, "", 1); got != panelRow {
			t.Errorf("%s's Stories copy differs from its Drift row beyond data-panel-topic:\n%s\n%s", id, got, panelRow)
		}
	}
	if strings.Contains(fullRowFor(stories, "sto_s1"), "data-panel-topic") {
		t.Error("sto_s1, not on a panel, carries data-panel-topic")
	}

	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if f := jsFunc(t, src, "rowMatches"); !strings.Contains(f, "if (!panelReached(row, parsed)) return false;") {
		t.Error("rowMatches does not first ask panelReached")
	}
	if f := jsFunc(t, src, "applyFilter"); !strings.Contains(f, "if (panelReached(row, parsed)) total++;") {
		t.Error("applyFilter counts rows panelReached leaves out")
	}
	for _, name := range []string{"applyOrder", "expandRow"} {
		if strings.Contains(jsFunc(t, src, name), "panelTopic") {
			t.Errorf("%s treats panel copies differently from other rows", name)
		}
	}
	if !strings.Contains(jsFunc(t, src, "consumeExpandParam"), `.panel.active tr.row[data-expand-url$=`) {
		t.Error("consumeExpandParam does not prefer the active tab's row")
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the filter's reach is checked only by the lines above")
	}
	data, _ := json.Marshal(rowDatasets(t, stories))
	prog := "var FILTER_KEYS = { status: 1, workflow: 1, assignee: 1, category: 1, tags: 1, tag: 1, kind: 1, task: 1 };\n" +
		"var TAG_FACETS = {}; var DEFAULT_ORDER = \"updated\";\n" +
		"function collapseAll() {} function applyOrder() {} function renderChips() {}\n" +
		"var location = { href: \"http://satelled/r/proj/#stories\", search: \"\", hash: \"#stories\" };\n" +
		"var history = { replaceState: function (_, __, url) { var u = new URL(url); location.href = url; location.search = u.search; location.hash = u.hash; } };\n" +
		"var rows = " + string(data) + ";\n" +
		"var input = { value: \"\", addEventListener: function () {} }, count = { textContent: \"\" };\n" +
		"var rs = Object.keys(rows).map(function (id) { return { id: id, dataset: rows[id], style: {}, getAttribute: function () { return null; } }; });\n" +
		"var panel = { dataset: { topic: \"stories\" }, querySelector: function (sel) { return sel === \".filterbar input\" ? input : sel === \".filter-count\" ? count : null; },\n" +
		"  querySelectorAll: function () { return rs; } };\n" +
		"var document = { querySelectorAll: function () { return [panel]; } };\n" +
		jsFunc(t, src, "syncFilterToURL") + jsFunc(t, src, "parseQuery") + jsFunc(t, src, "panelReached") +
		jsFunc(t, src, "rowMatches") + jsFunc(t, src, "applyFilter") + jsFunc(t, src, "initFilters") +
		"initFilters();\n" +
		"var out = {};\n" +
		"[\"\", \"workflow:delivery\", \"zzz\", \"workflow:fix\", \"workflow:fix status:all\", \"workflow:all\", \"workflow:all status:all\",\n" +
		" \"sto_d1\", \"t sto_d1\", \"sto_d2 status:all\", \"sto_s1\"].forEach(function (q) {\n" +
		"  input.value = q; applyFilter(panel);\n" +
		"  out[q] = rs.filter(function (r) { return r.style.display !== \"none\"; }).map(function (r) { return r.id; }).sort().concat([count.textContent]);\n" +
		"});\n" +
		"console.log(JSON.stringify(out));\n"
	f := filepath.Join(t.TempDir(), "reach.js")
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
	for q, want := range map[string][]string{
		"":                        {"sto_s1", "1 / 1"},
		"workflow:delivery":       {"sto_s1", "1 / 1"},
		"zzz":                     {"0 / 1"},
		"workflow:fix":            {"sto_d1", "1 / 3"},
		"workflow:fix status:all": {"sto_d1", "sto_d2", "2 / 3"},
		"workflow:all":            {"sto_d1", "sto_s1", "2 / 3"},
		"workflow:all status:all": {"sto_d1", "sto_d2", "sto_s1", "3 / 3"},
		"sto_d1":                  {"sto_d1", "1 / 2"},
		"t sto_d1":                {"sto_d1", "1 / 2"},
		"sto_d2 status:all":       {"sto_d2", "1 / 2"},
		"sto_s1":                  {"sto_s1", "1 / 1"},
	} {
		if !reflect.DeepEqual(got[q], want) {
			t.Errorf("filter %q shows %v, want %v", q, got[q], want)
		}
	}
}
