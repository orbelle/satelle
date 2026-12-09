package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/uipush"
)

func TestUIBoardMatchesStoryBoard(t *testing.T) {
	ids := boardSetup(t, `["think", "make", "ship"]`)
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".satelle", "workflows", "gone.toml"), "name = \"gone\"\n[states.todo]\nstart = true\n[states.done]\nterminal = true\n[[transition]]\nfrom = [\"todo\"]\nto = \"done\"\n")
	ids["unresolved"] = createID(t, "story", "create", "--title", "story without a workflow", "--workflow", "gone")
	if err := os.Remove(filepath.Join(dir, ".satelle", "workflows", "gone.toml")); err != nil {
		t.Fatal(err)
	}

	var b boardOut
	if err := json.Unmarshal([]byte(must(t, "story", "board", "--json")), &b); err != nil {
		t.Fatal(err)
	}
	want := mirror.Board{Columns: []mirror.BoardColumn{}}
	for _, c := range b.Columns {
		col := mirror.BoardColumn{Name: c.Name, Stories: []string{}}
		for _, s := range c.Stories {
			id, _ := s["id"].(string)
			col.Stories = append(col.Stories, id)
		}
		want.Columns = append(want.Columns, col)
	}
	names := []string{}
	for _, c := range want.Columns {
		names = append(names, c.Name)
	}
	if !slices.Equal(names, []string{"think", "make", "ship", "other", "unresolved"}) {
		t.Fatalf("story board columns %v: the fixture must cover phases, other and unresolved", names)
	}

	r, err := findRepo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveBinding(r, binding{Server: "https://satelle.dev", Project: "prj_bound", Slug: "bound"}); err != nil {
		t.Fatal(err)
	}
	store, err := mirror.Open(filepath.Join(t.TempDir(), "mirror.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mux := http.NewServeMux()
	(&mirror.IngestHandler{Store: store}).Mount(mux)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Satelle-Instance", config.SafeCurrentInstanceID())
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("SATELLE_SERVER_ENDPOINT", srv.URL)
	tempRootsOverride = []string{}
	t.Cleanup(func() { tempRootsOverride = nil })
	if err := withUISource(r, func(c uipush.Client, src uipush.Source) error { return c.Seed(context.Background(), src) }); err != nil {
		t.Fatal(err)
	}

	key := config.RepoKey(uiRepoRoot(r))
	payload, err := store.GetItem(context.Background(), key, mirror.KindBoard, mirror.BoardRowID)
	if err != nil {
		t.Fatalf("no board row pushed for %s: %v", key, err)
	}
	var got mirror.Board
	if err := json.Unmarshal([]byte(payload), &got); err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("pushed board %s\nstory board --json %s", gotJSON, wantJSON)
	}
	if !slices.Contains(got.Columns[4].Stories, ids["unresolved"]) {
		t.Errorf("unresolved column %v lacks %s", got.Columns[4].Stories, ids["unresolved"])
	}
	identity, err := store.GetItem(context.Background(), key, "identity", "meta")
	if err != nil {
		t.Fatal(err)
	}
	var meta mirror.IdentityMeta
	if err := json.Unmarshal([]byte(identity), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Hosted == nil || meta.Hosted.Server != "https://satelle.dev" || meta.Hosted.Project != "prj_bound" {
		t.Fatalf("pushed identity.hosted = %+v, want the binding", meta.Hosted)
	}
}
