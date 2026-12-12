package cli

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/ledgerrepl"
)

const reappliableRows = `[
	{"name":"attachment media type with parameters","kind":"attachment.added","payload":{"name":"plan","sha256":"SHA","media_type":"text/markdown; type=plan"}},
	{"name":"title cleared","kind":"item.updated","payload":{"title":""}},
	{"name":"body cleared","kind":"item.updated","payload":{"body":""}},
	{"name":"parent cleared","kind":"item.updated","payload":{"parent":""}},
	{"name":"tags cleared","kind":"item.updated","payload":{"tags":[]}},
	{"name":"assignees cleared","kind":"item.updated","payload":{"assignees":[]}},
	{"name":"singular assignee","kind":"item.updated","payload":{"assignee":"p"}},
	{"name":"singular assignee cleared","kind":"item.updated","payload":{"assignee":""}},
	{"name":"assignees win over assignee","kind":"item.updated","payload":{"assignee":"p","assignees":["q"]}},
	{"name":"criteria as given","kind":"item.updated","payload":{"criteria":["","x"]}},
	{"name":"category with origin","kind":"item.updated","payload":{"category":"ops","origin":{"machine":"m","role":"session","worktree":"w"}}},
	{"name":"every field","kind":"item.updated","payload":{"title":"-x","body":"line one\nit's","category":"c2","parent":"","criteria":["k2"],"tags":["g2"],"assignees":["p2"]}}
]`

func TestReapplyArgsReproduceEvents(t *testing.T) {
	var rows []struct {
		Name    string         `json:"name"`
		Kind    string         `json:"kind"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(reappliableRows), &rows); err != nil {
		t.Fatal(err)
	}
	isolate(t)
	must(t, "init")
	ran := 0
	for _, row := range rows {
		ran++
		t.Run(row.Name, func(t *testing.T) {
			id := createID(t, "story", "create", "--title", "t", "--body", "b", "--category", "c", "--criteria", "k", "--tag", "g", "--assignee", "p")
			l := runtimeLedger(t)
			sha := ""
			if row.Kind == item.KindAttachmentAdd {
				var err error
				if sha, err = l.PutBlob([]byte("# " + row.Name + "\n")); err != nil {
					t.Fatal(err)
				}
				row.Payload["sha256"] = sha
			}
			payload, err := json.Marshal(row.Payload)
			if err != nil {
				t.Fatal(err)
			}
			ev := ledger.Event{Item: id, Kind: row.Kind, Payload: payload}
			before, err := l.Read(id)
			if err != nil {
				t.Fatal(err)
			}
			want, err := item.Fold(append(slices.Clone(before), ev))
			if err != nil {
				t.Fatal(err)
			}
			argv, why := ledgerrepl.ReapplyArgs("story", id, ev, l.BlobPath(sha))
			if why != "" {
				t.Fatalf("ReapplyArgs refused: %s", why)
			}
			must(t, argv...)
			after, err := l.Read(id)
			if err != nil {
				t.Fatal(err)
			}
			got, err := item.Fold(after)
			if err != nil {
				t.Fatal(err)
			}
			if got.Title != want.Title || got.Body != want.Body || got.Category != want.Category || got.Parent != want.Parent ||
				!slices.Equal(got.Criteria, want.Criteria) || !slices.Equal(got.Tags, want.Tags) || !slices.Equal(got.Assignees, want.Assignees) {
				t.Fatalf("%q folds to %+v, want %+v", argv, got, want)
			}
			if row.Kind != item.KindAttachmentAdd {
				return
			}
			var wantAtt item.Attachment
			if err := ev.Decode(&wantAtt); err != nil {
				t.Fatal(err)
			}
			atts := item.FoldAttachments(after)
			last := atts[len(atts)-1]
			if last.Name != wantAtt.Name || last.SHA256 != wantAtt.SHA256 || last.MediaType != wantAtt.MediaType {
				t.Fatalf("%q attached %+v, want %+v", argv, last, wantAtt)
			}
		})
	}
	if ran == 0 {
		t.Fatal("no re-appliable row ran")
	}
}
