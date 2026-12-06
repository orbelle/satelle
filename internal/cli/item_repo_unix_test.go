//go:build !windows

package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func TestLegacyItemSyncsWithoutRepoEvent(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t)
	storeOn(t, a, root)
	id := createID(t, "story", "create", "--title", "legacy")
	must(t, "ledger", "push")
	onA := chainBytes(t, id)

	b := newMachine(t)
	storeOn(t, b, root)
	must(t, "ledger", "pull")
	if m := itemJSON(t, "story", id); m["repo"] != "self" {
		t.Fatalf("pulled repo %v, want self", m["repo"])
	}
	onB := chainBytes(t, id)
	if !bytes.Equal(onA, onB) || bytes.Contains(onB, []byte(`"repo"`)) {
		t.Fatalf("the chains differ or hold a repo:\nA %s\nB %s", onA, onB)
	}
}

func TestPulledItemWithUnknownRepo(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t)
	storeOn(t, a, root)
	writeRepos(t, a.dir, "web")
	id := createID(t, "story", "create", "--title", "p", "--repo", "web")
	must(t, "ledger", "push")

	b := newMachine(t)
	storeOn(t, b, root)
	must(t, "ledger", "pull")
	if out := must(t, "story", "list"); !strings.Contains(out, id) || !strings.Contains(out, " web ") {
		t.Fatalf("story list:\n%s", out)
	}
	if out := must(t, "story", "get", id); !strings.Contains(out, "web (not registered in .satelle/repos.toml; registered: self)") {
		t.Fatalf("story get:\n%s", out)
	}
	repos, _, _, _ := doctorRepos(t)
	found := false
	for _, is := range repos {
		found = found || (strings.Contains(is.Problem, id) && strings.Contains(is.Problem, "web") && strings.Contains(is.Fix, "satelle repo add web --origin"))
	}
	if !found {
		t.Fatalf("doctor names no unregistered target: %+v", repos)
	}
	before := chainBytes(t, id)
	out, err := run(t, "", "story", "seat", id, "--session", "s-1")
	if err == nil || !strings.Contains(out+err.Error(), "does not register") || !strings.Contains(out+err.Error(), "web") {
		t.Fatalf("seat: %v\n%s", err, out)
	}
	if !bytes.Equal(before, chainBytes(t, id)) {
		t.Fatal("a refused seat changed the chain")
	}
	writeRepos(t, b.dir, "web")
	mapRepos(t, b.dir, "web")
	must(t, "story", "seat", id, "--session", "s-1")
	repos, _, _, _ = doctorRepos(t)
	for _, is := range repos {
		if strings.Contains(is.Problem, id) {
			t.Fatalf("doctor still names %s: %+v", id, is)
		}
	}
}

func TestRemoteFireRefusesUnregisteredTarget(t *testing.T) {
	srv := fakeserver.Start(t, testToken)
	newMachine(t)
	must(t, "project", "create", "acme", "--bind", "--server", srv.URL)

	id := createID(t, "story", "create", "--title", "ghosted")
	plantRepo(t, id, "ghost")
	out, err := run(t, "", "remote", "fire", "ci", id)
	if err == nil || !strings.Contains(out+err.Error(), "does not register") || !strings.Contains(out+err.Error(), "ghost") {
		t.Fatalf("fire: %v\n%s", err, out)
	}
	if fireCalls(srv) != 0 || len(srv.Events("acme", id)) != 0 {
		t.Fatalf("fired %d, pushed %d events", fireCalls(srv), len(srv.Events("acme", id)))
	}

	task := createID(t, "task", "create", "--title", "release", "--input-tag", "t")
	input := createID(t, "story", "create", "--title", "input", "--tag", "t")
	plantRepo(t, input, "ghost")
	var it map[string]any
	if err := json.Unmarshal([]byte(must(t, "task", "get", task, "--json")), &it); err != nil || it["inputs"] == nil {
		t.Fatalf("task %v %v", it, err)
	}
	out, err = run(t, "", "remote", "fire", "ci", task)
	if err == nil || !strings.Contains(out+err.Error(), "ghost") {
		t.Fatalf("fire task: %v\n%s", err, out)
	}
	if fireCalls(srv) != 0 || len(srv.Events("acme", task)) != 0 || len(srv.Events("acme", input)) != 0 {
		t.Fatal("a refused task fire reached the server")
	}
}

const apiRegistered = "registered: self, api (tags: backend)"

func listRowOf(t *testing.T, id string) map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(must(t, "story", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r["id"] == id {
			return r
		}
	}
	t.Fatalf("story list --json lacks %s", id)
	return nil
}

func TestPulledUnregisteredRepoStoryNeedsARepo(t *testing.T) {
	m := newMachine(t)
	srv := fakeserver.Start(t, testToken)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	writeFile(t, filepath.Join(m.dir, ".satelle", reporeg.TrackedFile), "[repos.api]\norigin = \"https://github.com/o/api\"\ntags = [\"backend\"]\n")
	id := srv.SeedItem("shared", map[string]any{"kind": "story", "title": "from the MCP", "repo": "orbelle/ghost"})

	pull := must(t, "ledger", "pull")
	for _, want := range []string{"were not placed", id, apiRegistered} {
		if !strings.Contains(pull, want) {
			t.Fatalf("pull lacks %q:\n%s", want, pull)
		}
	}
	evs, err := runtimeLedger(t).Read(id)
	if err != nil || len(evs) != 1 || bytes.Contains(evs[0].Payload, []byte(`"workflow"`)) {
		t.Fatalf("the pulled chain is %d event(s) (%v), want only the seeded one with no workflow", len(evs), err)
	}
	text := must(t, "story", "get", id)
	for _, want := range []string{"needs a registered repo", apiRegistered} {
		if !strings.Contains(text, want) {
			t.Errorf("story get lacks %q:\n%s", want, text)
		}
	}
	if got := itemJSON(t, "story", id); got["needs_repo"] != true || got["workflow"] != "" {
		t.Errorf("story get --json needs_repo %v workflow %v, want true and none", got["needs_repo"], got["workflow"])
	}
	list := must(t, "story", "list")
	if !strings.Contains(list, id) || !strings.Contains(list, "needs-repo") || !strings.Contains(list, "need a registered repo (registered: self, api (tags: backend))") {
		t.Errorf("story list does not mark %s:\n%s", id, list)
	}
	if r := listRowOf(t, id); r["needs_repo"] != true {
		t.Errorf("story list --json row %v, want needs_repo true", r)
	}
	for _, args := range [][]string{{"ledger", "pull", "--help"}, {"help", "ledger-store"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"is not placed", "needs a registered repo", "several registered origins"} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s lacks %q", strings.Join(args, " "), want)
			}
		}
	}

	before := chainBytes(t, id)
	out, err := run(t, "", "story", "set", id, "--repo", "nope")
	if err == nil || !strings.Contains(out+err.Error(), "repo nope is not registered") {
		t.Fatalf("set --repo nope: %v\n%s", err, out)
	}
	if !bytes.Equal(before, chainBytes(t, id)) || itemJSON(t, "story", id)["needs_repo"] != true {
		t.Fatal("a refused set changed the chain or cleared the mark")
	}

	must(t, "story", "set", id, "--repo", "api")
	cfg, err := kernel.LoadConfig(filepath.Join(m.dir, ".satelle"))
	if err != nil {
		t.Fatal(err)
	}
	want, start, err := cfg.Resolver().WorkflowFor(item.Item{Kind: "story", Repo: "api"})
	if err != nil {
		t.Fatal(err)
	}
	got := itemJSON(t, "story", id)
	if got["workflow"] != want || got["status"] != start || got["repo"] != "api" || got["needs_repo"] != nil {
		t.Fatalf("after set --repo api: workflow %v status %v repo %v needs_repo %v, want %s %s api and no mark", got["workflow"], got["status"], got["repo"], got["needs_repo"], want, start)
	}
	if text := must(t, "story", "get", id); strings.Contains(text, "needs a registered repo") {
		t.Errorf("story get still marks the story:\n%s", text)
	}
	if list := must(t, "story", "list"); strings.Contains(list, "needs-repo") || strings.Contains(list, "need a registered repo") {
		t.Errorf("story list still marks the story:\n%s", list)
	}
	evs, err = runtimeLedger(t).Read(id)
	if err != nil || len(evs) != 4 {
		t.Fatalf("chain of %d event(s) (%v), want the seed and three more", len(evs), err)
	}
	var upd, placed map[string]any
	var mv item.Move
	if json.Unmarshal(evs[1].Payload, &upd) != nil || evs[1].Kind != item.KindUpdated || upd["repo"] != "api" || evs[1].Actor == item.PlacementActor {
		t.Errorf("event 1 %s by %s = %s, want the caller's repo change", evs[1].Kind, evs[1].Actor, evs[1].Payload)
	}
	if json.Unmarshal(evs[2].Payload, &placed) != nil || evs[2].Kind != item.KindUpdated || placed["workflow"] != want || evs[2].Actor != item.PlacementActor {
		t.Errorf("event 2 %s by %s = %s, want the placement's workflow", evs[2].Kind, evs[2].Actor, evs[2].Payload)
	}
	if json.Unmarshal(evs[3].Payload, &mv) != nil || evs[3].Kind != item.KindTransitioned || mv.From != "" || mv.To != start || evs[3].Actor != item.PlacementActor {
		t.Errorf("event 3 %s by %s = %s, want the placement's move to %s", evs[3].Kind, evs[3].Actor, evs[3].Payload, start)
	}
	must(t, "ledger", "push")
	if pull := must(t, "ledger", "pull"); strings.Contains(pull, "Placed") || strings.Contains(pull, "were not placed") {
		t.Errorf("a pull after the set placed or flagged:\n%s", pull)
	}

	_, w := storyFlow(t, id)
	state := otherState(t, w)
	moved := srv.SeedItem("shared", map[string]any{"kind": "story", "title": "migrated", "repo": "orbelle/ghost"})
	srv.SeedEvent("shared", moved, item.KindUpdated, "satelle-server", map[string]any{"moved_state": state, "moved_from": "src"})
	if pull := must(t, "ledger", "pull"); !strings.Contains(pull, "were not placed") || !strings.Contains(pull, moved) {
		t.Fatalf("pull of the migrated story:\n%s", pull)
	}
	must(t, "story", "set", moved, "--repo", "api")
	if got := itemJSON(t, "story", moved); got["workflow"] != want || got["status"] != state {
		t.Errorf("migrated story at %v/%v, want %s/%s", got["workflow"], got["status"], want, state)
	}
	evs, err = runtimeLedger(t).Read(moved)
	if err != nil || item.FindMoved(evs).Placed < 0 {
		t.Errorf("the migrated story's placement is not recorded (%v)", err)
	}
}
