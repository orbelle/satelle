package item

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func authoredChain(t *testing.T, payloads []json.RawMessage) []ledger.Event {
	t.Helper()
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	var out []ledger.Event
	prev := ""
	for i, raw := range payloads {
		e, err := ledger.NewEventWith(string(rune('a'+i)), at.Add(time.Duration(i)*time.Minute), "sto_a", KindUpdated, "a", raw, prev)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
		prev = e.Hash
	}
	return out
}

func withOrigin(t *testing.T, o *ledger.Origin) json.RawMessage {
	t.Helper()
	raw, err := ledger.WithOrigin(json.RawMessage(`{"title":"t"}`), o)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestFoldAuthorsGroupsDistinctPairs(t *testing.T) {
	ada := func(role, harness string) *ledger.Origin {
		return &ledger.Origin{Machine: "m", Role: role, Harness: harness, Worktree: "/w", Identity: "ada@example.com", Principal: "usr_1"}
	}
	evs := authoredChain(t, []json.RawMessage{
		withOrigin(t, ada(ledger.RolePerformer, "claude")),
		withOrigin(t, &ledger.Origin{Machine: "m", Role: ledger.RoleSession, Worktree: "/w", Identity: "bob@example.com", Principal: "usr_2"}),
		withOrigin(t, ada(ledger.RoleJudge, "codex")),
		withOrigin(t, ada(ledger.RolePerformer, "claude")),
		json.RawMessage(`{"title":"no origin"}`),
		withOrigin(t, &ledger.Origin{Machine: "m", Role: ledger.RoleNode, Worktree: "/w"}),
		json.RawMessage(`["not","an","object"]`),
	})
	if err := ledger.VerifyChain("sto_a", evs); err != nil {
		t.Fatal(err)
	}
	got := FoldAuthors(evs)
	want := []Author{
		{Principal: "usr_1", Identity: "ada@example.com", Harnesses: []string{"claude", "codex"}, Roles: []string{"judge", "performer"}},
		{Principal: "usr_2", Identity: "bob@example.com", Harnesses: []string{}, Roles: []string{"session"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("authors %+v\nwant %+v", got, want)
	}
	b, err := json.Marshal(got[1])
	if err != nil || string(b) != `{"principal":"usr_2","identity":"bob@example.com","harnesses":[],"roles":["session"]}` {
		t.Fatalf("marshal %s (%v)", b, err)
	}
}

func TestFoldAuthorsKeepsPreChangeIdentityApart(t *testing.T) {
	evs := authoredChain(t, []json.RawMessage{
		withOrigin(t, &ledger.Origin{Machine: "m", Role: ledger.RoleSession, Worktree: "/w", Identity: "ada@example.com"}),
		withOrigin(t, &ledger.Origin{Machine: "m", Role: ledger.RoleSession, Worktree: "/w", Identity: "ada@example.com", Principal: "usr_1"}),
	})
	if err := ledger.VerifyChain("sto_a", evs); err != nil {
		t.Fatal(err)
	}
	got := FoldAuthors(evs)
	want := []Author{
		{Identity: "ada@example.com", Harnesses: []string{}, Roles: []string{"session"}},
		{Principal: "usr_1", Identity: "ada@example.com", Harnesses: []string{}, Roles: []string{"session"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("authors %+v\nwant %+v", got, want)
	}
	if got := FoldAuthors(evs[:1]); len(got) != 1 || got[0].Principal != "" {
		t.Fatalf("pre-change authors %+v", got)
	}
}
