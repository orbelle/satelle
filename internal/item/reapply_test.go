package item

import (
	"testing"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func TestReappliable(t *testing.T) {
	att := func(name string, operator bool) string {
		if operator {
			return `{"name":"` + name + `","sha256":"x","media_type":"text/plain","operator":true}`
		}
		return `{"name":"` + name + `","sha256":"x","media_type":"text/plain"}`
	}
	origin := `"origin":{"machine":"m","role":"session","worktree":"w"}`
	storeTitle := raw(KindUpdated, `{"title":"a"}`)
	notReapplied := func(kind string) string {
		return `"` + kind + `" is not re-applied; only attachments and item.updated fields are`
	}
	cases := []struct {
		name  string
		tail  []ledger.Event
		local ledger.Event
		why   string
	}{
		{"attachment no same name", one(raw(KindAttachmentAdd, att("other.md", false)), storeTitle), raw(KindAttachmentAdd, att("notes.md", false)), ""},
		{"attachment same name", one(raw(KindAttachmentAdd, att("notes.md", false))), raw(KindAttachmentAdd, att("notes.md", false)), `the store attached "notes.md" after the fork`},
		{"operator record", nil, raw(KindAttachmentAdd, att("notes.md", true)), "an operator's record; the operator records it again"},
		{"category against store title", one(storeTitle), raw(KindUpdated, `{"category":"ops"}`), ""},
		{"body and criteria", one(storeTitle), raw(KindUpdated, `{"body":"b","criteria":["k"]}`), ""},
		{"origin skipped", one(storeTitle), raw(KindUpdated, `{"category":"ops",`+origin+`}`), ""},
		{"origin only", one(storeTitle), raw(KindUpdated, `{`+origin+`}`), "sets no field"},
		{"title against store title", one(storeTitle), raw(KindUpdated, `{"title":"b"}`), "the store set title after the fork"},
		{"fork at 0", one(raw(KindCreated, `{"kind":"story","title":"t"}`)), raw(KindUpdated, `{"title":"b"}`), "the store set title after the fork"},
		{"assignee against assignees", one(raw(KindUpdated, `{"assignees":["p"]}`)), raw(KindUpdated, `{"assignee":"q"}`), "the store set assignees after the fork"},
		{"repo", nil, raw(KindUpdated, `{"repo":"x"}`), "sets repo, which adopt does not re-apply"},
		{"empty", nil, raw(KindUpdated, `{}`), "sets no field"},
		{"moved state", nil, raw(KindUpdated, `{"title":"t","moved_state":"ready"}`), "a satelle-written update, not an edit"},
		{"transitioned", nil, raw(KindTransitioned, `{"from":"a","to":"b"}`), notReapplied(KindTransitioned)},
		{"seat bound", nil, raw(KindSeatBound, `{}`), notReapplied(KindSeatBound)},
		{"gate run", nil, raw(KindGateRun, `{}`), notReapplied(KindGateRun)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Reappliable(tc.tail, tc.local)
			if err != nil {
				t.Fatal(err)
			}
			if want := (Reapply{OK: tc.why == "", Why: tc.why}); got != want {
				t.Fatalf("Reappliable = %+v, want %+v", got, want)
			}
		})
	}
}
