//go:build !windows

package cli

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func TestPrincipalOriginPushesAndPulls(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t)
	storeOn(t, a, root)
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	id := createID(t, "story", "create", "--title", "authored", "--criteria", "c")
	must(t, "story", "set", id, "--title", "authored again")
	must(t, "ledger", "push")
	onA := chainBytes(t, id)
	_, evsA := readChain(t, id)
	if err := ledger.VerifyChain(id, evsA); err != nil {
		t.Fatalf("chain on A: %v", err)
	}

	b := newMachine(t)
	storeOn(t, b, root)
	must(t, "ledger", "pull")
	onB := chainBytes(t, id)
	if !bytes.Equal(onA, onB) {
		t.Fatalf("the pulled chain differs:\nA %s\nB %s", onA, onB)
	}
	_, evsB := readChain(t, id)
	if err := ledger.VerifyChain(id, evsB); err != nil {
		t.Fatalf("chain on B: %v", err)
	}
	seen := 0
	for _, e := range evsB {
		if e.Kind != item.KindCreated && e.Kind != item.KindUpdated {
			continue
		}
		seen++
		if _, o := eventOrigin(t, e); o.Principal != "usr_1" || o.Identity != "ada@example.com" {
			t.Fatalf("pulled %s origin %+v", e.Kind, o)
		}
	}
	if seen < 2 {
		t.Fatalf("%d created/updated events pulled", seen)
	}
	var got struct {
		Authors []item.Author `json:"authors"`
	}
	if err := json.Unmarshal([]byte(must(t, "story", "get", id, "--json")), &got); err != nil {
		t.Fatal(err)
	}
	want := []item.Author{{Principal: "usr_1", Identity: "ada@example.com", Harnesses: []string{}, Roles: []string{"session"}}}
	if !reflect.DeepEqual(got.Authors, want) {
		t.Fatalf("authors on B %+v, want %+v", got.Authors, want)
	}
}
