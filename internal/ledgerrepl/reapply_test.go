package ledgerrepl

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

type reapplyRow struct {
	Name    string          `json:"name"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
	Args    []string        `json:"args"`
	Why     string          `json:"why"`
}

const reapplyArgsRows = `[
	{"name": "attachment media type with parameters", "kind": "attachment.added", "payload": {"name": "plan", "sha256": "SHA", "media_type": "text/markdown; type=plan"}, "args": ["--name=plan", "--file=BLOB", "--type=text/markdown; type=plan"]},
	{"name": "attachment no media type", "kind": "attachment.added", "payload": {"name": "notes.md", "sha256": "SHA", "media_type": ""}, "why": "it records no media type, and attach would record application/octet-stream"},
	{"name": "attachment empty name", "kind": "attachment.added", "payload": {"name": "", "sha256": "SHA", "media_type": "text/plain"}, "why": "its name \"\" is blank, and attach would name it after the file"},
	{"name": "attachment blank name", "kind": "attachment.added", "payload": {"name": "  ", "sha256": "SHA", "media_type": "text/plain"}, "why": "its name \"  \" is blank, and attach would name it after the file"},
	{"name": "title cleared", "kind": "item.updated", "payload": {"title": ""}, "args": ["--title="]},
	{"name": "body cleared", "kind": "item.updated", "payload": {"body": ""}, "args": ["--body="]},
	{"name": "parent cleared", "kind": "item.updated", "payload": {"parent": ""}, "args": ["--parent="]},
	{"name": "tags cleared", "kind": "item.updated", "payload": {"tags": []}, "args": ["--replace", "--tag="]},
	{"name": "assignees cleared", "kind": "item.updated", "payload": {"assignees": []}, "args": ["--replace", "--assignee="]},
	{"name": "singular assignee", "kind": "item.updated", "payload": {"assignee": "p"}, "args": ["--replace", "--assignee=p"]},
	{"name": "singular assignee cleared", "kind": "item.updated", "payload": {"assignee": ""}, "args": ["--replace", "--assignee="]},
	{"name": "assignees win over assignee", "kind": "item.updated", "payload": {"assignee": "p", "assignees": ["q"]}, "args": ["--replace", "--assignee=q"]},
	{"name": "criteria as given", "kind": "item.updated", "payload": {"criteria": ["", "x"]}, "args": ["--replace", "--criteria=", "--criteria=x"]},
	{"name": "category with origin", "kind": "item.updated", "payload": {"category": "ops", "origin": {"machine": "m", "role": "session", "worktree": "w"}}, "args": ["--category=ops"]},
	{"name": "every field", "kind": "item.updated", "payload": {"title": "-x", "body": "line one\nit's", "category": "c2", "parent": "", "criteria": ["k2"], "tags": ["g2"], "assignees": ["p2"]}, "args": ["--title=-x", "--body=line one\nit's", "--category=c2", "--parent=", "--replace", "--criteria=k2", "--tag=g2", "--assignee=p2"]},
	{"name": "criteria cleared", "kind": "item.updated", "payload": {"criteria": []}, "why": "clears criteria, which set cannot write"},
	{"name": "body of a dash", "kind": "item.updated", "payload": {"body": "-"}, "why": "sets body to -, which set reads as stdin"},
	{"name": "untrimmed tag", "kind": "item.updated", "payload": {"tags": [" x"]}, "why": "sets tags to entries set would trim, drop or merge"},
	{"name": "repeated tag", "kind": "item.updated", "payload": {"tags": ["x", "x"]}, "why": "sets tags to entries set would trim, drop or merge"},
	{"name": "empty tag", "kind": "item.updated", "payload": {"tags": [""]}, "why": "sets tags to entries set would trim, drop or merge"},
	{"name": "untrimmed assignee", "kind": "item.updated", "payload": {"assignee": " p"}, "why": "sets assignee to entries set would trim, drop or merge"}
]`

func reapplyRows(t *testing.T) []reapplyRow {
	t.Helper()
	var rows []reapplyRow
	if err := json.Unmarshal([]byte(reapplyArgsRows), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestReapplyArgs(t *testing.T) {
	const id, blob = "sto_0123abcd", "/r/blobs/abc"
	for _, row := range reapplyRows(t) {
		t.Run(row.Name, func(t *testing.T) {
			e := ledger.Event{Item: id, Kind: row.Kind, Payload: row.Payload}
			argv, why := ReapplyArgs("story", id, e, blob)
			if why != row.Why {
				t.Fatalf("reason %q, want %q", why, row.Why)
			}
			if row.Why != "" {
				if argv != nil {
					t.Fatalf("argv %q with a reason", argv)
				}
				return
			}
			verb := "set"
			if row.Kind == item.KindAttachmentAdd {
				verb = "attach"
			}
			var want []string
			for _, a := range row.Args {
				want = append(want, strings.Replace(a, "BLOB", blob, 1))
			}
			if want = append([]string{"story", verb, id}, want...); !slices.Equal(argv, want) {
				t.Fatalf("argv\n %q\nwant\n %q", argv, want)
			}
		})
	}
}

func TestCommand(t *testing.T) {
	got := Command([]string{"story", "set", "sto_0123abcd", "--title=-x", "--body=line one\nit's", "--replace", "--tag=", "--type=text/markdown; type=plan"})
	want := "satelle story set sto_0123abcd --title='-x' --body='line one\nit'\\''s' --replace --tag='' --type='text/markdown; type=plan'"
	if got != want {
		t.Fatalf("Command\n %s\nwant\n %s", got, want)
	}
}

func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"item.updated":     "item.updated",
		"session x":        "session x",
		"a\n      satelle": `"a\n      satelle"`,
		"a\rb":             `"a\rb"`,
		"a\u2028b":         `"a\u2028b"`,
		"\xff":             `"\xff"`,
	} {
		if got := oneLine(in); got != want {
			t.Errorf("oneLine(%q) = %s, want %s", in, got, want)
		}
	}
}
