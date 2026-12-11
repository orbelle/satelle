package herdr

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOwnedNamesTheModDirAndLayoutFiles(t *testing.T) {
	home := t.TempDir()
	dirs, files := Owned(home)
	if want := filepath.Join(home, "mods", "satelle"); !slices.Equal(dirs, []string{want}) {
		t.Errorf("dirs = %v, want [%s]", dirs, want)
	}
	for _, rel := range []string{"layouts/satelle.json", "layouts/satelle.svg", "layouts/satelle-board.json"} {
		if !slices.Contains(files, filepath.Join(home, filepath.FromSlash(rel))) {
			t.Errorf("files lack %s: %v", rel, files)
		}
	}
	for _, f := range files {
		if filepath.Dir(f) == filepath.Join(home, "mods", "satelle") {
			t.Errorf("a mod file %s is listed beside the mod dir", f)
		}
	}
}

func TestRecordedHomesReadsTheInstallRecord(t *testing.T) {
	sat := t.TempDir()
	if got := RecordedHomes(sat); len(got) != 0 {
		t.Fatalf("no record: homes = %v", got)
	}
	home := t.TempDir()
	if _, err := Install(home, sat, false); err != nil {
		t.Fatal(err)
	}
	got := RecordedHomes(sat)
	if !slices.Equal(got, []string{homeKey(home)}) {
		t.Errorf("homes = %v, want [%s]", got, homeKey(home))
	}
	if err := os.WriteFile(recordPath(sat), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RecordedHomes(sat); got != nil {
		t.Errorf("an unreadable record: homes = %v, want none", got)
	}
}
