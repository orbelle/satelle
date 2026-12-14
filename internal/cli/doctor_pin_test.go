package cli

import (
	"context"
	"os"
	"path/filepath"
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

func TestDoctorShowsTheDeclaredOrigin(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	declaredFixture(t, dir)

	issues, notes := originPinReport(t)
	decl := pinNotes(notes, "from [repo] origin on main")
	if len(issues) != 0 || len(pinNotes(notes, " from ")) != 1 || len(decl) != 1 || !strings.HasSuffix(decl[0], "(governs)") {
		t.Fatalf("issues %+v, notes %q; want one governing note from [repo] origin on main", issues, notes)
	}
	if len(pinNotes(notes, "none declared")) != 0 {
		t.Fatalf("notes %q; a declared factory reports no missing line", notes)
	}

	must(t, "project", "pin-origin")
	issues, notes = originPinReport(t)
	person, decl := pinNotes(notes, "from person"), pinNotes(notes, "from [repo] origin on main")
	if len(issues) != 0 || len(person) != 1 || len(decl) != 1 || !strings.HasSuffix(person[0], "(governs)") || strings.HasSuffix(decl[0], "(governs)") {
		t.Fatalf("issues %+v, notes %q; want the person's pin to govern over the declaration", issues, notes)
	}
}

func TestDoctorNamesADeclarationNotYetOnMain(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	bare := filepath.Join(t.TempDir(), "origin.git")
	gittest.Git(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	originFixture(t, dir, bare)
	declareOrigin(t, dir, bare)
	issues, notes := originPinReport(t)
	if len(issues) != 0 || len(pinNotes(notes, "set in this work tree but not on main")) != 1 || len(pinNotes(notes, "none declared")) != 1 {
		t.Fatalf("issues %+v, notes %q; want the missing line and that the work tree's declaration is not on main", issues, notes)
	}
}

func TestDoctorReportsTheMissingDeclaration(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "satelle")
	gittest.Git(t, dir, "remote", "add", "origin", "https://example.invalid/o/factory.git")
	wantMissing := func(when string) {
		t.Helper()
		issues, notes := originPinReport(t)
		missing := pinNotes(notes, "none declared")
		if len(issues) != 0 || len(missing) != 1 {
			t.Fatalf("%s: issues %+v, notes %q; want only the missing-line note", when, issues, notes)
		}
		for _, w := range []string{"optional information", "never an issue"} {
			if !strings.Contains(missing[0], w) {
				t.Errorf("%s: note %q lacks %q", when, missing[0], w)
			}
		}
		for _, w := range []string{"fix", "[repo] origin =", "example.invalid/o/factory"} {
			if strings.Contains(missing[0], w) {
				t.Errorf("%s: note %q holds %q; an undeclared origin carries no fix", when, missing[0], w)
			}
		}
		for _, n := range pinNotes(notes, "") {
			if strings.Contains(n, "fix:") {
				t.Errorf("%s: origin-pin note %q carries a fix line", when, n)
			}
		}
		if len(pinNotes(notes, "delivery items")) != 1 {
			t.Errorf("%s: notes %q; want the delivery note", when, notes)
		}
	}
	wantMissing("no gate run")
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
	wantMissing("a gate run")
	if _, err := os.Stat(kernel.OriginPinPath(r.Runtime)); !os.IsNotExist(err) {
		t.Fatal("the doctor wrote an origin pin")
	}
}
