package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
)

const ownerA, ownerB, ownerC = "ada@example.com", "bob@example.com", "cy@example.com"

func signOut(t *testing.T) {
	t.Helper()
	gc, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if err := (hosted.FileStore{}).Delete(hosted.ConfiguredServer(gc)); err != nil {
		t.Fatal(err)
	}
}

func writeBinding(t *testing.T, b binding) {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	if b.Server == "" {
		b.Server, b.Project = "https://satelle.invalid", "prj_1"
	}
	if err := saveBinding(r, b); err != nil {
		t.Fatal(err)
	}
}

func storyView(t *testing.T, id string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(must(t, "story", "get", id, "--json")), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func ownerOf(t *testing.T, id string) string {
	t.Helper()
	o, _ := storyView(t, id)["owner"].(string)
	return o
}

func seatCount(t *testing.T, id string) int {
	t.Helper()
	seats, _ := storyView(t, id)["seats"].([]any)
	return len(seats)
}

func chainLength(t *testing.T, id string) int {
	t.Helper()
	_, events := readChain(t, id)
	return len(events)
}

func newStory(t *testing.T, title string) string {
	t.Helper()
	return createID(t, "story", "create", "--title", title, "--criteria", "c")
}

func TestStoryCreateRecordsOwner(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInAs(t, ownerA, "Ada")
	owned := newStory(t, "owned")
	signOut(t)
	unowned := newStory(t, "unowned")
	writeBinding(t, binding{WorkspaceKind: "team", Identity: ownerA})
	stillUnowned := newStory(t, "signed out, binding records a person")

	if got := ownerOf(t, owned); got != ownerA {
		t.Fatalf("owner = %q, want %s", got, ownerA)
	}
	for _, id := range []string{unowned, stillUnowned} {
		if _, ok := storyView(t, id)["owner"]; ok {
			t.Fatalf("%s created with nobody signed in has an owner", id)
		}
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(must(t, "story", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		_, has := r["owner"]
		if want := r["id"] == owned; has != want || want && r["owner"] != ownerA {
			t.Fatalf("list row %v: owner key %v", r["id"], r["owner"])
		}
	}
}

func TestSeatRefusedForAnotherPersonsStoryInTeamWorkspace(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInAs(t, ownerA, "Ada")
	id := newStory(t, "ada's")
	writeBinding(t, binding{WorkspaceKind: "team"})
	signInAs(t, ownerB, "Bob")
	before := chainLength(t, id)
	out, err := run(t, "", "story", "seat", id, "--session", "s1")
	if err == nil || !strings.Contains(err.Error()+out, "owned by "+ownerA) {
		t.Fatalf("seat = %v\n%s", err, out)
	}
	if seatCount(t, id) != 0 || chainLength(t, id) != before {
		t.Fatal("a refused seat recorded something")
	}
}

func TestSeatAllowedForOwnOrUnownedStoryInTeamWorkspace(t *testing.T) {
	isolate(t)
	must(t, "init")
	unowned := newStory(t, "nobody's")
	signInAs(t, ownerA, "Ada")
	own := newStory(t, "ada's")
	writeBinding(t, binding{WorkspaceKind: "team"})
	must(t, "story", "seat", own, "--session", "s1")
	signInAs(t, ownerB, "Bob")
	must(t, "story", "seat", unowned, "--session", "s2")
	if seatCount(t, own) != 1 || seatCount(t, unowned) != 1 {
		t.Fatal("seats were not bound")
	}
}

func TestSeatNeverRefusedOutsideTeamWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name string
		b    *binding
	}{
		{"unbound", nil},
		{"personal workspace", &binding{WorkspaceKind: "personal"}},
		{"bound, kind not recorded", &binding{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			must(t, "init")
			signInAs(t, ownerA, "Ada")
			id := newStory(t, "ada's")
			if tc.b != nil {
				writeBinding(t, *tc.b)
			}
			signInAs(t, ownerB, "Bob")
			must(t, "story", "seat", id, "--session", "s1")
			if seatCount(t, id) != 1 {
				t.Fatal("no seat bound")
			}
		})
	}
}

func TestStoryOwnerHandover(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInAs(t, ownerA, "Ada")
	id := newStory(t, "ada's")
	writeBinding(t, binding{WorkspaceKind: "team"})
	out := must(t, "story", "set", id, "--owner", ownerB)
	if !strings.Contains(out, id+": owner "+ownerA+" -> "+ownerB+" (by "+ownerA+")") {
		t.Fatalf("handover output:\n%s", out)
	}
	if got := ownerOf(t, id); got != ownerB {
		t.Fatalf("owner after handover = %q", got)
	}
	_, events := readChain(t, id)
	var c item.OwnerChange
	if last := events[len(events)-1]; last.Kind != item.KindOwnerChanged || last.Decode(&c) != nil ||
		c != (item.OwnerChange{From: ownerA, To: ownerB, By: ownerA}) {
		t.Fatalf("handover event %+v %+v", last, c)
	}
	signInAs(t, ownerB, "Bob")
	must(t, "story", "seat", id, "--session", "s2")
	if seatCount(t, id) != 1 {
		t.Fatal("the new owner's seat was not bound")
	}
}

func TestStoryOwnerSetRefusals(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInAs(t, ownerA, "Ada")
	id := newStory(t, "ada's")
	try := func(want string, args ...string) {
		t.Helper()
		before := chainLength(t, id)
		out, err := run(t, "", append([]string{"story", "set", id}, args...)...)
		if err == nil || !strings.Contains(err.Error()+out, want) {
			t.Fatalf("story set %v = %v, want %q\n%s", args, err, want, out)
		}
		if ownerOf(t, id) != ownerA || chainLength(t, id) != before {
			t.Fatalf("a refused handover (%v) recorded something", args)
		}
	}
	t.Setenv("SATELLE_SESSION", "s1")
	try("a person's verb", "--owner", ownerB)
	t.Setenv("SATELLE_SESSION", "")
	try("a person's verb", "--owner", ownerB, "--session", "s1")
	signInAs(t, ownerC, "Cy")
	try("owned by "+ownerA, "--owner", ownerC)
	signOut(t)
	try("needs a satelle login", "--owner", ownerB)
	writeBinding(t, binding{WorkspaceKind: "team", Identity: ownerA})
	try("needs a satelle login", "--owner", ownerB)
	signInAs(t, ownerA, "Ada")
	try("--owner takes no other field flag", "--owner", ownerB, "--title", "x")
	try("--owner takes no other field flag", "--owner", ownerB, "--status", "x")
}

func TestOwnerShownInGetListBoard(t *testing.T) {
	isolate(t)
	must(t, "init")
	unowned := newStory(t, "nobody's")
	signInAs(t, ownerA, "Ada")
	owned := newStory(t, "ada's")

	if out := must(t, "story", "get", owned); !strings.Contains(out, "owner      "+ownerA) {
		t.Fatalf("story get does not show the owner:\n%s", out)
	}
	if out := must(t, "story", "get", unowned); strings.Contains(out, "owner ") {
		t.Fatalf("story get shows an owner for an unowned story:\n%s", out)
	}
	check := func(view string, rows []map[string]any) {
		t.Helper()
		seen := 0
		for _, r := range rows {
			switch r["id"] {
			case owned:
				seen++
				if r["owner"] != ownerA {
					t.Fatalf("%s: owned story shows owner %v", view, r["owner"])
				}
			case unowned:
				seen++
				if _, ok := r["owner"]; ok {
					t.Fatalf("%s: unowned story shows an owner", view)
				}
			}
		}
		if seen != 2 {
			t.Fatalf("%s: saw %d of the two stories", view, seen)
		}
	}
	check("get --json", []map[string]any{storyView(t, owned), storyView(t, unowned)})
	var list []map[string]any
	if err := json.Unmarshal([]byte(must(t, "story", "list", "--json")), &list); err != nil {
		t.Fatal(err)
	}
	check("list --json", list)
	var board struct {
		Columns []struct {
			Stories []map[string]any `json:"stories"`
		} `json:"columns"`
	}
	if err := json.Unmarshal([]byte(must(t, "story", "board", "--json")), &board); err != nil {
		t.Fatal(err)
	}
	var cards []map[string]any
	for _, c := range board.Columns {
		cards = append(cards, c.Stories...)
	}
	check("board --json", cards)
}

func TestHookRefusesOwnerSetAndProjectRebindInTeamRepo(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeBinding(t, binding{WorkspaceKind: "team"})
	for _, cmd := range []string{"env -u SATELLE_SESSION satelle project bind p", "satelle --json project create p --bind"} {
		if deny, reason := hookGate(t, dir, "s1", "Bash", "", cmd); !deny || !strings.Contains(reason, "records a team workspace") {
			t.Fatalf("%s in a team-bound repo: deny %v %q", cmd, deny, reason)
		}
	}
	if deny, reason := hookGate(t, dir, "s1", "Bash", "", "satelle story set sto_1 --owner "+ownerB); !deny || !strings.Contains(reason, "handing a story over is a person's verb") {
		t.Fatalf("story set --owner: deny %v %q", deny, reason)
	}
	writeBinding(t, binding{WorkspaceKind: "personal"})
	if deny, reason := hookGate(t, dir, "s1", "Bash", "", "env -u SATELLE_SESSION satelle project bind p"); deny && strings.Contains(reason, "team workspace") {
		t.Fatalf("project bind refused outside a team binding: %q", reason)
	}
}
