package ledger

import (
	"errors"
	"testing"
)

func TestMovedRecordRoundTrips(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.MovedRecord("sto_a"); ok || err != nil {
		t.Fatalf("MovedRecord before any mark = %v, %v", ok, err)
	}
	want := MovedTo{Project: "dest", ProjectID: "prj_1", Item: "sto_b"}
	if err := s.MarkMoved("sto_a", want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.MovedRecord("sto_a")
	if err != nil || !ok || got != want {
		t.Fatalf("MovedRecord = %+v, %v, %v; want %+v", got, ok, err, want)
	}
	if events, err := s.Read("sto_a"); err != nil || len(events) != 0 {
		t.Fatalf("marking wrote to the chain: %d event(s), %v", len(events), err)
	}
	if err := s.MarkMoved("../x", want); err == nil {
		t.Error("an invalid item id was marked")
	}
	s.SetReadOnly("test")
	if err := s.MarkMoved("sto_c", want); !errors.Is(err, ErrReadOnly) {
		t.Errorf("a read-only store marked: %v", err)
	}
}

func TestMovedToText(t *testing.T) {
	for _, c := range []struct {
		to   MovedTo
		want string
	}{
		{MovedTo{Project: "dest", ProjectID: "prj_1", Item: "sto_b"}, "project dest (prj_1) as sto_b"},
		{MovedTo{Project: "dest", Item: "sto_b"}, "project dest as sto_b"},
	} {
		if got := c.to.Text(); got != c.want {
			t.Errorf("Text() = %q, want %q", got, c.want)
		}
	}
}
