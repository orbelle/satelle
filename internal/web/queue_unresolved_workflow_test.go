package web

import (
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/mirror"
)

func TestQueueRowUnresolvedWorkflow(t *testing.T) {
	snap := queueSnapshot()
	snap.Queues = append(snap.Queues, raw(mirror.Item{ID: "que_gone", Kind: "queue", Title: "Gone queue", Status: "alpha", Workflow: "gone",
		Inputs: &item.Selection{Kind: "story", Status: "alpha"}, Trigger: &item.Trigger{Task: "tas_1"},
		CreatedAt: activityT0, UpdatedAt: activityT0}))
	srv := mirrorWith(t, snap)
	frag := httpGetBody(t, srv.URL+"/r/proj/fragment/queues")

	gone := rowHTML(t, frag, "queue", "que_gone")
	for _, want := range []string{`data-unresolved="1"`, `<span class="unresolved-mark"`, "workflow unresolved: gone"} {
		if !strings.Contains(gone, want) {
			t.Errorf("que_gone row lacks %q: %s", want, gone)
		}
	}
	if strings.Contains(gone, "data-terminal") {
		t.Errorf("que_gone is marked terminal, though its workflow is unknown: %s", gone)
	}

	live := rowHTML(t, frag, "queue", "que_1")
	if strings.Contains(live, "data-unresolved") || strings.Contains(live, "unresolved-mark") {
		t.Errorf("que_1, whose workflow resolves, is marked unresolved: %s", live)
	}

	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if !strings.Contains(src, `row.dataset.unresolved === "1"`) {
		t.Error(`app.js's rowMatches does not read row.dataset.unresolved === "1"`)
	}
	if !strings.Contains(jsFunc(t, src, "isItemPanel"), `t === "queues"`) {
		t.Error("isItemPanel does not cover the queues panel, so the active filter skips queue rows")
	}
}
