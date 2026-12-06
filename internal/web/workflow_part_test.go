package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/mirror"
)

// partWorkflowSnapshot is the shared fixture plus a part workflow named
// <part>/<workflow>, the way a part's workflows reach satelled's mirror.
func partWorkflowSnapshot() mirror.Snapshot {
	snap := fixtureSnapshot()
	part := &mirror.Workflow{
		Name: "x/infra", Part: "x",
		States: []mirror.WorkflowState{
			{Name: "intake", Start: true},
			{Name: "shipped", Terminal: true},
		},
		Transitions: []mirror.WorkflowTransition{{From: []string{"intake"}, To: "shipped"}},
	}
	snap.Docs = append(append([]json.RawMessage{}, snap.Docs...),
		raw(mirror.Doc{Kind: mirror.DocKindWorkflows, Name: "x/infra", Source: ".satelle/workflows/infra.toml", Body: "name = \"infra\"", Workflow: part}))
	return snap
}

func getBody(t *testing.T, u string) (int, string) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestPartWorkflowPageLoads: a part workflow named <part>/<workflow> opens
// from the Workflows view row, its fragment/workflow link, and the expanded
// row's Open workflow link.
func TestPartWorkflowPageLoads(t *testing.T) {
	srv := mirrorWith(t, partWorkflowSnapshot())

	code, home := getBody(t, srv.URL+"/r/proj/")
	if code != http.StatusOK {
		t.Fatalf("/r/proj/: %d", code)
	}
	const expand = `data-expand-url="fragment/workflow/x/infra"`
	if !strings.Contains(home, expand) {
		t.Fatalf("Workflows view has no row link %s", expand)
	}

	// AC1: the row's expand URL, resolved against the page's base, loads.
	base, _ := url.Parse("/r/proj/")
	ref, _ := url.Parse("fragment/workflow/x/infra")
	path := base.ResolveReference(ref).Path
	if path != "/r/proj/fragment/workflow/x/infra" {
		t.Fatalf("expand URL resolves to %q", path)
	}
	code, frag := getBody(t, srv.URL+path)
	if code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, code, frag)
	}
	for _, want := range []string{`<ol class="route-line"`, "intake", "shipped"} {
		if !strings.Contains(frag, want) {
			t.Errorf("fragment lacks %q", want)
		}
	}
	if code, _ := getBody(t, srv.URL+"/r/proj/fragment/workflow/x%2Finfra"); code != http.StatusOK {
		t.Errorf("escaped part name: %d", code)
	}
	if code, _ := getBody(t, srv.URL+"/r/proj/fragment/workflow/x/nothing"); code != http.StatusNotFound {
		t.Errorf("unknown part workflow: %d, want 404", code)
	}
	if code, _ := getBody(t, srv.URL+"/r/proj/fragment/workflow/flow"); code != http.StatusOK {
		t.Errorf("flat workflow name: %d", code)
	}

	// AC2: the expanded row's Open workflow link loads the workflow page.
	const open = `href="doc/workflows/x/infra"`
	if !strings.Contains(frag, open) {
		t.Fatalf("fragment has no %s", open)
	}
	code, page := getBody(t, srv.URL+"/r/proj/doc/workflows/x/infra")
	if code != http.StatusOK {
		t.Fatalf("/r/proj/doc/workflows/x/infra: %d %s", code, page)
	}
	for _, want := range []string{"<h1>x/infra</h1>", "route-line", ".satelle/workflows/infra.toml"} {
		if !strings.Contains(page, want) {
			t.Errorf("workflow page lacks %q", want)
		}
	}
}
