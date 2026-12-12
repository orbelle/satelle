package herdr

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestChangedNamesAHandEditedModAndLayout(t *testing.T) {
	home, sat := t.TempDir(), t.TempDir()
	if _, err := Install(home, sat, false); err != nil {
		t.Fatal(err)
	}
	var want []Kept
	for _, rel := range []string{"mods/satelle/main.js", "layouts/satelle.json"} {
		p := filepath.Join(homeKey(home), filepath.FromSlash(rel))
		f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("\n// edited by hand\n"); err != nil {
			t.Fatal(err)
		}
		f.Close()
		want = append(want, Kept{p, ReasonChanged})
	}
	rel := retired[0]
	rec, err := loadRecord(sat)
	if err != nil {
		t.Fatal(err)
	}
	rec.Homes[homeKey(home)][rel] = sum([]byte("as satelle wrote it"))
	if err := saveRecord(sat, rec); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(homeKey(home), filepath.FromSlash(rel))
	if err := os.WriteFile(p, []byte("changed by hand"), 0o644); err != nil {
		t.Fatal(err)
	}
	want = append(want, Kept{p, ReasonRetired})

	kept, recorded, err := Changed(home, sat)
	if err != nil || !recorded {
		t.Fatalf("Changed: recorded = %v, err = %v", recorded, err)
	}
	if !slices.Equal(kept, want) {
		t.Errorf("kept = %v, want %v", kept, want)
	}
}

func TestChangedLeavesAnOutOfDateInstall(t *testing.T) {
	home, sat := t.TempDir(), t.TempDir()
	if _, err := Install(home, sat, false); err != nil {
		t.Fatal(err)
	}
	rec, err := loadRecord(sat)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"layouts/satelle.json", "mods/satelle/main.js"} {
		older := []byte("an older copy satelle installed of " + rel)
		if err := os.WriteFile(filepath.Join(homeKey(home), filepath.FromSlash(rel)), older, 0o644); err != nil {
			t.Fatal(err)
		}
		rec.Homes[homeKey(home)][rel] = sum(older)
	}
	if err := saveRecord(sat, rec); err != nil {
		t.Fatal(err)
	}
	kept, recorded, err := Changed(home, sat)
	if err != nil || !recorded || len(kept) != 0 {
		t.Errorf("an out-of-date install: kept = %v, recorded = %v, err = %v; want nothing kept", kept, recorded, err)
	}
	if err := os.Remove(filepath.Join(homeKey(home), "layouts", "satelle.svg")); err != nil {
		t.Fatal(err)
	}
	if kept, _, err := Changed(home, sat); err != nil || len(kept) != 0 {
		t.Errorf("a removed file: kept = %v, err = %v; want nothing kept", kept, err)
	}
}

func TestChangedWithoutARecordForTheHome(t *testing.T) {
	home := t.TempDir()
	if kept, recorded, err := Changed(home, t.TempDir()); err != nil || recorded || kept != nil {
		t.Errorf("no record: kept = %v, recorded = %v, err = %v", kept, recorded, err)
	}
	sat := t.TempDir()
	if _, err := Install(t.TempDir(), sat, false); err != nil {
		t.Fatal(err)
	}
	if kept, recorded, err := Changed(home, sat); err != nil || recorded || kept != nil {
		t.Errorf("a record for another home: kept = %v, recorded = %v, err = %v", kept, recorded, err)
	}
}
