package kernel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func movedKernel(t *testing.T) (*Kernel, item.Item) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	it, err := k.Create(item.Fields{Kind: ptr("note"), Title: ptr("moving"), Criteria: ptr([]string{"works"})}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	return k, it
}

func refusedMoved(t *testing.T, err error, want string) {
	t.Helper()
	var mv *ItemMoved
	if !errors.As(err, &mv) || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want an ItemMoved naming %s", err, want)
	}
}

func TestUpdateRefusesItemMovedByRecord(t *testing.T) {
	k, it := movedKernel(t)
	to := ledger.MovedTo{Project: "dest", ProjectID: "prj_1", Item: "not_new"}
	if err := k.Ledger.MarkMoved(it.ID, to); err != nil {
		t.Fatal(err)
	}
	before, _ := k.Ledger.Read(it.ID)
	_, err := k.Update(it.ID, item.Fields{Title: ptr("changed")}, "tester")
	refusedMoved(t, err, "project dest (prj_1) as not_new")
	_, err = k.Transition(context.Background(), it.ID, "done", "tester")
	refusedMoved(t, err, "not_new")
	if after, _ := k.Ledger.Read(it.ID); len(after) != len(before) {
		t.Fatalf("a refused change appended: %d event(s), want %d", len(after), len(before))
	}
	if got, ok := k.MovedTo(it); !ok || got != to {
		t.Fatalf("MovedTo = %+v, %v", got, ok)
	}
}

func TestUpdateRefusesItemMovedByChain(t *testing.T) {
	k, it := movedKernel(t)
	if _, err := k.Ledger.Append(it.ID, item.KindUpdated, "satelle-server", map[string]any{"moved_to_project": "other", "moved_to_item": "not_abc"}); err != nil {
		t.Fatal(err)
	}
	_, err := k.Update(it.ID, item.Fields{Title: ptr("changed")}, "tester")
	refusedMoved(t, err, "project other as not_abc")
}

func TestUnmovedItemIsNotRefused(t *testing.T) {
	k, it := movedKernel(t)
	if _, ok := k.MovedTo(it); ok {
		t.Fatal("an unmoved item reads as moved")
	}
	if _, err := k.Update(it.ID, item.Fields{Title: ptr("changed")}, "tester"); err != nil {
		t.Fatal(err)
	}
}
