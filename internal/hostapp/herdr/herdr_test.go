package herdr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestEmbeddedFilesMatchShipped(t *testing.T) {
	var rels []string
	for _, f := range Files() {
		rels = append(rels, f.Rel)
		if len(f.Body) == 0 {
			t.Errorf("%s is empty", f.Rel)
		}
	}
	if got := strings.Join(rels, ","); got != "mods/satelle/main.js,mods/satelle/mod.json,layouts/satelle.json,layouts/satelle.svg" {
		t.Fatalf("shipped files = %s", got)
	}
	layout := string(Files()[2].Body)
	for _, want := range []string{`"mod": "satelle"`, `"preview": "layouts/satelle.svg"`} {
		if !strings.Contains(layout, want) {
			t.Errorf("layouts/satelle.json lacks %s", want)
		}
	}
}

func TestResolveHome(t *testing.T) {
	homes := map[string]string{"linux": "/home/u", "darwin": "/Users/u", "windows": `C:\Users\u`}
	defaults := map[string]string{"linux": "/home/u/.config/herdr-app", "darwin": "/Users/u/.config/herdr-app", "windows": `C:\Users\u\.config\herdr-app`}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, c := range []struct {
			name, env, setting, want string
			src                      Source
		}{
			{"nothing", "", "", defaults[goos], SourceDefault},
			{"env", "/env/herdr", "", "/env/herdr", SourceEnv},
			{"setting", "", "/set/herdr", "/set/herdr", SourceSetting},
			{"env+setting", "/env/herdr", "/set/herdr", "/set/herdr", SourceSetting},
		} {
			got, src := Resolve(goos, homes[goos], c.env, c.setting)
			if got != c.want || src != c.src {
				t.Errorf("%s/%s: Resolve = %q, %v; want %q, %v", goos, c.name, got, src, c.want, c.src)
			}
		}
	}
}

func write(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstallAndRefreshRule(t *testing.T) {
	home, sat := t.TempDir(), t.TempDir()
	if res, _ := Refresh(home, sat); !res.NotInstalled {
		t.Fatalf("refresh before install = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(home, "mods")); err == nil {
		t.Fatal("refresh before install wrote into herdr's home")
	}
	taken := filepath.Join(home, "layouts", "satelle.svg")
	write(t, taken, []byte("someone else's"))
	res, err := Install(home, sat, false, PlacementRight)
	if err != nil || len(res.Written) != 3 || len(res.Kept) != 1 || res.Kept[0].Path != taken {
		t.Fatalf("install over a taken name = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(taken); string(b) != "someone else's" {
		t.Fatal("install replaced a taken name satelle never wrote")
	}
	if res, _ = Install(home, sat, true, PlacementRight); len(res.Written) != 1 || len(res.Current) != 3 {
		t.Fatalf("install --force = %+v", res)
	}
	main := filepath.Join(home, "mods", "satelle", "main.js")
	if err := os.Remove(main); err != nil {
		t.Fatal(err)
	}
	res, err = Refresh(home, sat)
	if err != nil || len(res.Kept) != 1 || res.Kept[0].Path != main || res.Kept[0].Reason != ReasonMissing {
		t.Fatalf("refresh with a removed file = %+v, %v", res, err)
	}
	if _, err := os.Stat(main); err == nil {
		t.Fatal("refresh put back a file removed outside satelle")
	}
	if res, _ = Install(home, sat, false, PlacementRight); len(res.Written) != 1 || res.Written[0] != main {
		t.Fatalf("install after a removal = %+v", res)
	}
	if b, _ := os.ReadFile(main); !bytes.Equal(b, Files()[0].Body) {
		t.Fatal("main.js is not the shipped content")
	}
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	if res, _ = Refresh(home, sat); !res.HomeGone {
		t.Fatalf("refresh of a gone home = %+v", res)
	}
	if res, err = Install(home, sat, false, PlacementRight); err != ErrNoHome {
		t.Fatalf("install into a missing home = %+v, %v", res, err)
	}
	if _, err := os.Stat(home); err == nil {
		t.Fatal("install created herdr's home")
	}
}

func TestEmbeddedPanelReadsVersionEachRefresh(t *testing.T) {
	main := string(Files()[0].Body)
	for _, want := range []string{`exec("satelle", ["version"]`, `"satelle-footer"`, `"satelle version unknown"`} {
		if !strings.Contains(main, want) {
			t.Errorf("embedded main.js lacks %s", want)
		}
	}
	start := strings.Index(main, "  refresh(cx) {")
	end := strings.Index(main, "  watch(cwd, on, cx) {")
	if start < 0 || end < start {
		t.Fatalf("cannot locate refresh in embedded main.js (refresh at %d, watch at %d)", start, end)
	}
	if !strings.Contains(main[start:end], "this.loadVersion(") {
		t.Error("refresh does not call this.loadVersion, so the footer would not follow satelle update")
	}
	for _, v := range regexp.MustCompile(`\d+\.\d+\.\d+`).FindAllString(main, -1) {
		if v != "0.0.0" {
			t.Errorf("embedded main.js hard-codes version %s; the footer must come from satelle version", v)
		}
	}
}

func layoutNode(t *testing.T, n map[string]any, id string) (node, parent map[string]any) {
	t.Helper()
	kids, _ := n["children"].([]any)
	for _, k := range kids {
		c := k.(map[string]any)
		if c["id"] == id {
			return c, n
		}
		if got, p := layoutNode(t, c, id); got != nil {
			return got, p
		}
	}
	return nil, nil
}

func childIDs(n map[string]any) []string {
	var ids []string
	kids, _ := n["children"].([]any)
	for _, k := range kids {
		ids = append(ids, k.(map[string]any)["id"].(string))
	}
	return ids
}

func countID(n map[string]any, id string) int {
	c := 0
	if n["id"] == id {
		c++
	}
	kids, _ := n["children"].([]any)
	for _, k := range kids {
		c += countID(k.(map[string]any), id)
	}
	return c
}

func TestParsePlacement(t *testing.T) {
	if p, err := ParsePlacement(""); err != nil || p != PlacementRight {
		t.Errorf("ParsePlacement(\"\") = %q, %v; want right", p, err)
	}
	for _, want := range Placements() {
		if p, err := ParsePlacement(string(want)); err != nil || p != want {
			t.Errorf("ParsePlacement(%q) = %q, %v", want, p, err)
		}
	}
	_, err := ParsePlacement("left")
	if err == nil {
		t.Fatal("ParsePlacement(left) accepted")
	}
	for _, want := range []string{"tab", "bottom", "right"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not name %s", err, want)
		}
	}
}

func TestPlacementLayouts(t *testing.T) {
	shippedRight, err := shipped.ReadFile("files/layouts/satelle.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range Placements() {
		t.Run(string(p), func(t *testing.T) {
			files := PlacementFiles(p)
			var rels []string
			for _, f := range files {
				rels = append(rels, f.Rel)
			}
			if got := strings.Join(rels, ","); got != strings.Join(order, ",") {
				t.Fatalf("rel paths = %s", got)
			}
			body := files[2].Body
			var root map[string]any
			if err := json.Unmarshal(body, &root); err != nil {
				t.Fatalf("layouts/satelle.json: %v", err)
			}
			if root["preview"] != "layouts/satelle.svg" {
				t.Errorf("preview = %v", root["preview"])
			}
			if n := countID(root, "stories"); n != 1 {
				t.Fatalf("%d stories nodes, want 1", n)
			}
			stories, parent := layoutNode(t, root, "stories")
			if c, _ := stories["content"].(map[string]any); c["mod"] != "satelle" {
				t.Errorf("stories content = %v", stories["content"])
			}
			props, hasProps := stories["content"].(map[string]any)["props"].(map[string]any)
			if board := p != PlacementRight; board != (hasProps && props["board"] == true) {
				t.Errorf("stories props = %v, want board %v", props, board)
			}
			if p == PlacementRight && hasProps {
				t.Errorf("right: stories carries props %v", props)
			}
			watch, _ := layoutNode(t, root, "satelle-watch")
			if watch == nil {
				t.Fatal("no satelle-watch block")
			}
			if props, _ := watch["content"].(map[string]any)["props"].(map[string]any); props["watch"] != "stories" {
				t.Errorf("satelle-watch props = %v", props)
			}
			switch p {
			case PlacementRight:
				if !bytes.Equal(body, shippedRight) {
					t.Error("the right layout is not today's layout")
				}
				if parent["id"] != "work-body" || strings.Join(childIDs(parent), ",") != "main,stories,panel" {
					t.Errorf("right: stories under %v among %v", parent["id"], childIDs(parent))
				}
			case PlacementBottom:
				if parent["id"] != "work" || strings.Join(childIDs(parent), ",") != "tabs,work-body,stories,status,satelle-watch" {
					t.Errorf("bottom: stories under %v among %v", parent["id"], childIDs(parent))
				}
				wb, _ := layoutNode(t, root, "work-body")
				if countID(wb, "stories") != 0 {
					t.Error("bottom: stories still beside the panes")
				}
			case PlacementTab:
				if parent["type"] != "stack" || parent["active"] != "main" || fmt.Sprint(parent["header"]) != "map[content:tabs height:28]" || strings.Join(childIDs(parent), ",") != "main,stories" {
					t.Errorf("tab: stories in %v", parent)
				}
				wb, _ := layoutNode(t, root, "work-body")
				if ids := childIDs(wb); len(ids) == 0 || ids[0] != parent["id"] {
					t.Errorf("tab: the stack is not the first child of work-body: %v", ids)
				}
			}
		})
	}
}

func TestRefreshKeepsPlacement(t *testing.T) {
	home, sat := t.TempDir(), t.TempDir()
	if res, err := Install(home, sat, false, PlacementBottom); err != nil || res.Placement != PlacementBottom {
		t.Fatalf("install bottom = %+v, %v", res, err)
	}
	rec, err := loadRecord(sat)
	if err != nil {
		t.Fatal(err)
	}
	key := homeKey(home)
	for _, f := range PlacementFiles(PlacementBottom) {
		old := []byte("older " + f.Rel)
		write(t, filepath.Join(home, filepath.FromSlash(f.Rel)), old)
		rec.Homes[key][f.Rel] = sum(old)
	}
	if err := saveRecord(sat, rec); err != nil {
		t.Fatal(err)
	}
	res, err := Refresh(home, sat)
	if err != nil || len(res.Written) != 4 || res.Placement != PlacementBottom {
		t.Fatalf("refresh = %+v, %v", res, err)
	}
	for _, f := range PlacementFiles(PlacementBottom) {
		if b, _ := os.ReadFile(filepath.Join(home, filepath.FromSlash(f.Rel))); !bytes.Equal(b, f.Body) {
			t.Errorf("refresh did not keep the bottom %s", f.Rel)
		}
	}
	if rec, _ = loadRecord(sat); rec.Placements[key] != PlacementBottom {
		t.Errorf("recorded placement after refresh = %q", rec.Placements[key])
	}

	legacy := filepath.Join(t.TempDir(), "legacy")
	entry := map[string]string{}
	for _, f := range Files() {
		old := []byte("older " + f.Rel)
		write(t, filepath.Join(legacy, filepath.FromSlash(f.Rel)), old)
		entry[f.Rel] = sum(old)
	}
	homes := map[string]map[string]string{homeKey(legacy): entry}
	b, _ := json.Marshal(map[string]any{"homes": homes})
	write(t, recordPath(sat), b)
	if res, err = Refresh(legacy, sat); err != nil || res.Placement != PlacementRight {
		t.Fatalf("legacy refresh = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(legacy, "layouts", "satelle.json")); !bytes.Equal(b, Files()[2].Body) {
		t.Error("a record with no placement did not refresh the right layout")
	}
}

func TestInstallMovesBetweenPlacements(t *testing.T) {
	home, sat := t.TempDir(), t.TempDir()
	if _, err := Install(home, sat, false, PlacementBottom); err != nil {
		t.Fatal(err)
	}
	res, err := Install(home, sat, false, PlacementTab)
	if err != nil || len(res.Kept) != 0 || len(res.Written) != 2 {
		t.Fatalf("install tab over bottom = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "layouts", "satelle.json")); !bytes.Equal(b, PlacementFiles(PlacementTab)[2].Body) {
		t.Error("install tab did not write the tab layout")
	}
}
