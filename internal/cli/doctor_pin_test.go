package cli

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func originPinReport(t *testing.T) ([]doctorIssue, []string) {
	t.Helper()
	return checkOriginPin(context.Background(), mustDoctorInput(t, ""))
}

func pinNotes(notes []string, sub string) []string {
	var out []string
	for _, n := range notes {
		if strings.HasPrefix(n, checkOriginPinName+": ") && strings.Contains(n, sub) {
			out = append(out, n)
		}
	}
	return out
}

func TestDoctorShowsEachPinAndItsSource(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	url := registeredFixture(t, dir)
	must(t, "project", "pin-origin")
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveBinding(r, binding{Server: "https://example.invalid", Project: "p1", Slug: "beta", Repositories: newBoundRepos([]string{"orbelle/beta"})}); err != nil {
		t.Fatal(err)
	}

	issues, notes := originPinReport(t)
	person, registry, bound := pinNotes(notes, "from person"), pinNotes(notes, "from registry factory/origin at "), pinNotes(notes, "satelle.dev project beta binds no repository")
	if len(issues) != 0 || len(person) != 1 || len(registry) != 1 || len(bound) != 1 {
		t.Fatalf("issues %+v, notes %q; want a person, a registry and a binding note", issues, notes)
	}
	if !strings.HasSuffix(person[0], "(governs)") || strings.HasSuffix(registry[0], "(governs)") {
		t.Fatalf("notes %q; want the person's pin to govern", notes)
	}

	if err := os.Remove(kernel.OriginPinPath(r.Runtime)); err != nil {
		t.Fatal(err)
	}
	_, notes = originPinReport(t)
	if registry = pinNotes(notes, "from registry factory/origin"); len(registry) != 1 || !strings.HasSuffix(registry[0], "(governs)") {
		t.Fatalf("notes %q; with no override the registry governs", notes)
	}

	e, _, _ := gittest.SSHOrigin(t, "e")
	registerCheckout(t, dir, e)
	issues, _ = originPinReport(t)
	if len(issues) != 1 || !strings.Contains(issues[0].Problem, "registries disagree") || !strings.Contains(issues[0].Problem, url[strings.Index(url, gittest.SSHHost):len(url)-len(".git")]) {
		t.Fatalf("issues %+v; want one registry conflict", issues)
	}
}

func TestDoctorFlagsNoPinSourceOnceGatesRan(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "satelle")
	if issues, notes := originPinReport(t); len(issues) != 0 || len(pinNotes(notes, "none:")) != 1 {
		t.Fatalf("no source and no gate run: issues %+v, notes %q; want only a note", issues, notes)
	}
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	k, err := r.open()
	if err != nil {
		t.Fatal(err)
	}
	kind, title := "story", "t"
	it, err := k.Create(item.Fields{Kind: &kind, Title: &title}, "ada")
	if err == nil {
		_, err = k.Ledger.Append(it.ID, item.KindGateRun, "ada", gate.Result{Transition: "a->b", Gate: "g", Result: gate.Accept})
	}
	k.Close()
	if err != nil {
		t.Fatal(err)
	}
	issues, _ := originPinReport(t)
	if len(issues) != 1 || !strings.Contains(issues[0].Problem, "no source names this repository's origin") || !strings.Contains(issues[0].Fix, "satelle project pin-origin") || !strings.Contains(issues[0].Fix, "factory") || !strings.Contains(issues[0].Fix, "satelle.dev") {
		t.Fatalf("issues %+v; want one naming the three remedies", issues)
	}
	if _, err := os.Stat(kernel.OriginPinPath(r.Runtime)); !os.IsNotExist(err) {
		t.Fatal("the doctor wrote an origin pin")
	}
}
