package item

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/reporeg"
)

func TestTargetPrefersRegisteredAs(t *testing.T) {
	if got := (Item{}).Target(); got != reporeg.Self {
		t.Errorf("empty repo target %q, want self", got)
	}
	if got := (Item{Repo: "o/x"}).Target(); got != "o/x" {
		t.Errorf("unresolved target %q, want o/x", got)
	}
	it := Item{Repo: "o/x", RegisteredAs: "x"}
	if got := it.Target(); got != "x" {
		t.Errorf("resolved target %q, want x", got)
	}
	reg := reporeg.Registry{Tracked: map[string]reporeg.Entry{"y": {URL: "https://github.com/o/x"}}}
	it.ResolveWith(reg)
	if it.Target() != "y" || it.Repo != "o/x" {
		t.Errorf("re-resolved target %q repo %q, want y and o/x", it.Target(), it.Repo)
	}
	it.ResolveWith(reporeg.Registry{})
	if it.Target() != "o/x" || it.RegisteredAs != "" {
		t.Errorf("resolved with no registry: target %q registered %q, want o/x and none", it.Target(), it.RegisteredAs)
	}
	b, err := json.Marshal(Item{Repo: "o/x", RegisteredAs: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "RegisteredAs") || strings.Contains(string(b), `"x"`) {
		t.Errorf("json %s carries the in-memory registered name", b)
	}
}
