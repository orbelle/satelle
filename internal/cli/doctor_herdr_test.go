package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hostapp/herdr"
)

func doctorHerdrIssues(t *testing.T) ([]doctorIssue, doctorReport, string) {
	t.Helper()
	out, _ := run(t, "", "doctor", "--json")
	var rep doctorReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, out)
	}
	var found []doctorIssue
	for _, is := range rep.Issues {
		if is.Check == checkHerdrName {
			found = append(found, is)
		}
	}
	return found, rep, out
}

func TestDoctorNamesAHerdrFileChangedOutsideSatelle(t *testing.T) {
	dir := isolate(t)
	home := isolateHerdr(t, true)
	must(t, "herdr", "install")
	mod := panelPath(home, "mods/satelle/main.js")
	if err := os.WriteFile(mod, []byte("edited by hand"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := func(where string, found []doctorIssue, out string) {
		t.Helper()
		if len(found) != 1 || !strings.Contains(found[0].Problem, mod) || !strings.Contains(found[0].Problem, herdr.ReasonChanged) || found[0].Fix != herdrForceFix || found[0].Resolve != "" {
			t.Errorf("%s: want one herdr issue naming %s as %s fixed by %s, got %+v\n%s", where, mod, herdr.ReasonChanged, herdrForceFix, found, out)
		}
	}

	t.Chdir(t.TempDir())
	found, _, out := doctorHerdrIssues(t)
	want("outside a repo", found, out)
	if !slices.ContainsFunc(doctorChecks(mustDoctorInput(t, "")), func(c doctorCheck) bool { return c.name == checkHerdrName }) {
		t.Error("the herdr check does not run outside a repo")
	}

	t.Chdir(dir)
	must(t, "init")
	found, _, out = doctorHerdrIssues(t)
	want("inside a repo", found, out)

	text, _ := run(t, "", "doctor")
	for _, s := range []string{mod, herdr.ReasonChanged, herdrForceFix} {
		if !strings.Contains(text, s) {
			t.Errorf("doctor output lacks %q:\n%s", s, text)
		}
	}
}

func TestDoctorLeavesAnOutOfDateHerdrInstall(t *testing.T) {
	isolate(t)
	home := isolateHerdr(t, true)
	found, rep, out := doctorHerdrIssues(t)
	if len(found) != 0 || slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.HasPrefix(n, checkHerdrName+":") }) {
		t.Errorf("no herdr-panel.json: want no herdr issue or note, got %+v\n%s", found, out)
	}

	must(t, "herdr", "install")
	rel := "mods/satelle/main.js"
	older := []byte("an older copy satelle installed")
	if err := os.WriteFile(panelPath(home, rel), older, 0o644); err != nil {
		t.Fatal(err)
	}
	recPath := filepath.Join(config.GlobalDir(), herdr.RecordName)
	b, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Homes map[string]map[string]string `json:"homes"`
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(older)
	for h := range rec.Homes {
		rec.Homes[h][rel] = hex.EncodeToString(s[:])
	}
	if b, err = json.Marshal(rec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recPath, b, 0o644); err != nil {
		t.Fatal(err)
	}

	found, _, out = doctorHerdrIssues(t)
	if len(found) != 0 || strings.Contains(out, herdr.ReasonChanged) {
		t.Errorf("an out-of-date install is named as %s: %+v\n%s", herdr.ReasonChanged, found, out)
	}
}

func TestDoctorHelpNamesTheHerdrCheck(t *testing.T) {
	isolate(t)
	help := strings.Join(strings.Fields(must(t, "doctor", "--help")), " ")
	for _, s := range []string{
		"herdr a herdr mod or layout file",
		"sha256 differs from the one satelle herdr install recorded for it in ~/.satelle/herdr-panel.json",
		herdrForceFix,
		"(versions, upgrade, projects, herdr, sync)",
	} {
		if !strings.Contains(help, s) {
			t.Errorf("satelle doctor --help lacks %q", s)
		}
	}
}
