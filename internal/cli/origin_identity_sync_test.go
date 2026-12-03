package cli

import (
	"os"
	"slices"
	"testing"

	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/wire"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func TestIdentityOriginVerifiesAndSyncs(t *testing.T) {
	srv := fakeserver.Start(t, testToken)
	newMachine(t)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	id := createID(t, "story", "create", "--title", "before sign-in", "--criteria", "c")
	_, before := readChain(t, id)
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	must(t, "story", "set", id, "--title", "after sign-in")
	if err := os.WriteFile("plan.md", []byte("p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "story", "attach", id, "--name", "plan", "--file", "plan.md")
	must(t, "ledger", "push")

	_, local := readChain(t, id)
	if err := ledger.VerifyChain(id, local); err != nil {
		t.Fatalf("local chain: %v", err)
	}
	if !slices.Equal(hashesOf(local[:len(before)]), hashesOf(before)) {
		t.Fatal("events written before sign-in changed")
	}
	stored := wire.FromProtos(srv.Events("shared", id))
	if err := ledger.VerifyChain(id, stored); err != nil {
		t.Fatalf("store chain: %v", err)
	}
	if !slices.Equal(hashesOf(local), hashesOf(stored)) {
		t.Fatalf("local %d events, store %d: hashes differ", len(local), len(stored))
	}
	with, without := 0, 0
	for i, e := range stored {
		if len(e.Payload) == 0 {
			continue
		}
		keys, o := eventOrigin(t, e)
		_, has := keys["identity"]
		_, hasPrincipal := keys["principal"]
		switch {
		case i < len(before) && (has || hasPrincipal):
			t.Fatalf("pre-sign-in %s carries identity %q principal %q", e.Kind, o.Identity, o.Principal)
		case i < len(before):
			without++
		case o.Identity != "ada@example.com" || o.Principal != "usr_1":
			t.Fatalf("signed-in %s identity %q principal %q", e.Kind, o.Identity, o.Principal)
		default:
			with++
		}
	}
	if with == 0 || without == 0 {
		t.Fatalf("%d events with identity, %d without", with, without)
	}
}
