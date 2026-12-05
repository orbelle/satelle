package kernel

import (
	"errors"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestResolverServesOwnerNameOnItsPart(t *testing.T) {
	wfs := map[string]*workflow.Workflow{"x/infra": {Name: "x/infra", Part: "x"}}
	it := item.Item{ID: "i", Repo: "o/x", Workflow: "x/infra"}
	one := reporeg.Registry{Tracked: map[string]reporeg.Entry{"x": {URL: "https://github.com/o/x"}}}
	res := Resolver{Workflows: wfs, Repos: one}
	if got := res.Item(it); got.Target() != "x" || got.Repo != "o/x" {
		t.Fatalf("Item: target %q repo %q, want x and o/x", got.Target(), got.Repo)
	}
	if err := res.Serves(wfs["x/infra"], it); err != nil {
		t.Fatalf("Serves: %v", err)
	}
	if _, err := res.ItemWorkflow(it); err != nil {
		t.Fatalf("ItemWorkflow: %v", err)
	}
	two := reporeg.Registry{Tracked: map[string]reporeg.Entry{
		"x":  {URL: "https://github.com/o/x"},
		"x2": {URL: "https://github.com/o/x.git"},
	}}
	for name, r := range map[string]Resolver{"two entries": {Workflows: wfs, Repos: two}, "no registry": {Workflows: wfs}} {
		var m *TargetMismatch
		if _, err := r.ItemWorkflow(it); !errors.As(err, &m) {
			t.Errorf("%s: ItemWorkflow err %v, want *TargetMismatch", name, err)
		}
	}
}
