//go:build !windows

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func movedStory(t *testing.T) string {
	t.Helper()
	newMachine(t)
	id := createID(t, "story", "create", "--title", "moved away", "--criteria", "c")
	if _, err := runtimeLedger(t).Append(id, item.KindUpdated, "satelle-server", map[string]any{"moved_to_project": "other", "moved_to_item": "sto_abc"}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestGetAndListShowMovedItem(t *testing.T) {
	id := movedStory(t)
	if out := must(t, "story", "get", id); !strings.Contains(out, "moved      to project other as sto_abc") {
		t.Errorf("story get:\n%s", out)
	}
	var got struct {
		MovedTo struct{ Project, Item string } `json:"moved_to"`
	}
	if err := json.Unmarshal([]byte(must(t, "story", "get", id, "--json")), &got); err != nil || got.MovedTo.Project != "other" || got.MovedTo.Item != "sto_abc" {
		t.Errorf("story get --json moved_to = %+v, %v", got.MovedTo, err)
	}
	out := must(t, "story", "list")
	var row string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, id) {
			row = l
		}
	}
	if !strings.Contains(row, " moved ") || !strings.Contains(out, "1 item(s) moved to another project: "+id+" → project other as sto_abc") {
		t.Errorf("story list:\n%s", out)
	}
	var rows []struct {
		ID      string                          `json:"id"`
		MovedTo *struct{ Project, Item string } `json:"moved_to"`
	}
	if err := json.Unmarshal([]byte(must(t, "story", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id && (r.MovedTo == nil || r.MovedTo.Project != "other" || r.MovedTo.Item != "sto_abc") {
			t.Errorf("story list --json moved_to = %+v", r.MovedTo)
		}
	}
}

func TestSetRefusesMovedItem(t *testing.T) {
	id := movedStory(t)
	before, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	_, w := storyFlow(t, id)
	for _, args := range [][]string{
		{"story", "set", id, "--title", "x"},
		{"story", "set", id, "--status", otherState(t, w)},
		{"story", "set", id, "--reselect", "default"},
	} {
		_, err := run(t, "", args...)
		if err == nil || !strings.Contains(err.Error(), "other") || !strings.Contains(err.Error(), "sto_abc") {
			t.Errorf("satelle %s = %v, want a refusal naming the target", strings.Join(args, " "), err)
		}
	}
	if after, _ := runtimeLedger(t).Read(id); len(after) != len(before) {
		t.Fatalf("a refused set appended: %d event(s), want %d", len(after), len(before))
	}
}
