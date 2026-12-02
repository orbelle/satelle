package herdr

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestEmbeddedFilesMatchShipped(t *testing.T) {
	var rels []string
	bodies := map[string][]byte{}
	for _, f := range Files() {
		rels = append(rels, f.Rel)
		bodies[f.Rel] = f.Body
		if len(f.Body) == 0 {
			t.Errorf("%s is empty", f.Rel)
		}
	}
	if got := strings.Join(rels, ","); got != "mods/satelle/main.js,mods/satelle/mod.json,layouts/satelle.json,layouts/satelle.svg,layouts/satelle-board.json,layouts/satelle-board.svg" {
		t.Fatalf("shipped files = %s", got)
	}
	for layout, preview := range map[string]string{"layouts/satelle.json": "layouts/satelle.svg", "layouts/satelle-board.json": "layouts/satelle-board.svg"} {
		root := parseLayout(t, layout, bodies[layout])
		if root["preview"] != preview {
			t.Errorf("%s preview = %v, want %s", layout, root["preview"], preview)
		}
		stories, _ := layoutNode(t, root, "stories")
		if c, _ := stories["content"].(map[string]any); c["mod"] != "satelle" {
			t.Errorf("%s stories content = %v", layout, stories["content"])
		}
	}
	if bytes.Equal(bodies["layouts/satelle.svg"], bodies["layouts/satelle-board.svg"]) {
		t.Error("the two looks share one preview image")
	}
}

func parseLayout(t *testing.T, rel string, body []byte) map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return root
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
	res, err := Install(home, sat, false)
	if err != nil || len(res.Written) != 5 || len(res.Kept) != 1 || res.Kept[0].Path != taken {
		t.Fatalf("install over a taken name = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(taken); string(b) != "someone else's" {
		t.Fatal("install replaced a taken name satelle never wrote")
	}
	if res, _ = Install(home, sat, true); len(res.Written) != 1 || len(res.Current) != 5 {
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
	if res, _ = Install(home, sat, false); len(res.Written) != 1 || res.Written[0] != main {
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
	if res, err = Install(home, sat, false); err != ErrNoHome {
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

func panelBlocks(n map[string]any) int {
	c := 0
	if content, _ := n["content"].(map[string]any); content["mod"] == "satelle" {
		if props, _ := content["props"].(map[string]any); props["watch"] == nil {
			c++
		}
	}
	kids, _ := n["children"].([]any)
	for _, k := range kids {
		c += panelBlocks(k.(map[string]any))
	}
	return c
}

func TestLooks(t *testing.T) {
	bodies := map[string][]byte{}
	for _, f := range Files() {
		bodies[f.Rel] = f.Body
	}
	for _, layout := range []string{"layouts/satelle.json", "layouts/satelle-board.json"} {
		t.Run(layout, func(t *testing.T) {
			root := parseLayout(t, layout, bodies[layout])
			if n := countID(root, "stories"); n != 1 {
				t.Fatalf("%d stories nodes, want 1", n)
			}
			if n := panelBlocks(root); n != 1 {
				t.Errorf("%d stories panel blocks, want 1", n)
			}
			stories, parent := layoutNode(t, root, "stories")
			lo, okLo := stories["min"].(float64)
			hi, okHi := stories["max"].(float64)
			if !okLo || !okHi || lo >= hi {
				t.Errorf("stories min %v max %v", stories["min"], stories["max"])
			}
			if stories["resizable"] != true {
				t.Errorf("stories resizable = %v, want true", stories["resizable"])
			}
			props, hasProps := stories["content"].(map[string]any)["props"].(map[string]any)
			watch, _ := layoutNode(t, root, "satelle-watch")
			if watch == nil {
				t.Fatal("no satelle-watch block")
			}
			if wp, _ := watch["content"].(map[string]any)["props"].(map[string]any); wp["watch"] != "stories" {
				t.Errorf("satelle-watch props = %v", wp)
			}
			switch layout {
			case "layouts/satelle.json":
				if hasProps {
					t.Errorf("list: stories carries props %v", props)
				}
				if parent["id"] != "work-body" || strings.Join(childIDs(parent), ",") != "main,stories,panel" {
					t.Errorf("list: stories under %v among %v", parent["id"], childIDs(parent))
				}
			case "layouts/satelle-board.json":
				if !hasProps || props["board"] != true {
					t.Errorf("board: stories props = %v", props)
				}
				if parent["id"] != "work" || strings.Join(childIDs(parent), ",") != "tabs,work-body,stories,status,satelle-watch" {
					t.Errorf("board: stories under %v among %v", parent["id"], childIDs(parent))
				}
				wb, _ := layoutNode(t, root, "work-body")
				if countID(wb, "stories") != 0 {
					t.Error("board: stories still beside the panes")
				}
			}
		})
	}
}

func legacyRecord(t *testing.T, home, sat string) {
	t.Helper()
	entry := map[string]string{}
	for _, rel := range order[:4] {
		old := []byte("v1.0.217 bottom " + rel)
		write(t, filepath.Join(home, filepath.FromSlash(rel)), old)
		entry[rel] = sum(old)
	}
	key := homeKey(home)
	b, _ := json.Marshal(map[string]any{
		"homes":      map[string]map[string]string{key: entry},
		"placements": map[string]string{key: "bottom"},
	})
	write(t, recordPath(sat), b)
}

func TestRefreshDropsRecordedPlacement(t *testing.T) {
	home, sat := t.TempDir(), t.TempDir()
	legacyRecord(t, home, sat)
	res, err := Refresh(home, sat)
	if err != nil || len(res.Written) != 6 || len(res.Kept) != 0 {
		t.Fatalf("refresh = %+v, %v", res, err)
	}
	for _, f := range Files() {
		if b, _ := os.ReadFile(filepath.Join(home, filepath.FromSlash(f.Rel))); !bytes.Equal(b, f.Body) {
			t.Errorf("refresh did not write the shipped %s", f.Rel)
		}
	}
	raw, err := os.ReadFile(recordPath(sat))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "placements") {
		t.Errorf("the record still holds the placement:\n%s", raw)
	}
	rec, err := loadRecord(sat)
	if err != nil || len(rec.Homes[homeKey(home)]) != 6 {
		t.Errorf("record after refresh = %+v, %v", rec, err)
	}
}

func TestRefreshWritesANewlyShippedFile(t *testing.T) {
	home, sat := t.TempDir(), t.TempDir()
	if _, err := Install(home, sat, false); err != nil {
		t.Fatal(err)
	}
	rec, err := loadRecord(sat)
	if err != nil {
		t.Fatal(err)
	}
	key := homeKey(home)
	board := []string{"layouts/satelle-board.json", "layouts/satelle-board.svg"}
	for _, rel := range board {
		delete(rec.Homes[key], rel)
		if err := os.Remove(filepath.Join(home, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveRecord(sat, rec); err != nil {
		t.Fatal(err)
	}
	res, err := Refresh(home, sat)
	if err != nil || len(res.Written) != 2 || len(res.Kept) != 0 {
		t.Fatalf("refresh of a record without the board = %+v, %v", res, err)
	}
	for i, rel := range board {
		if want := filepath.Join(key, filepath.FromSlash(rel)); res.Written[i] != want {
			t.Errorf("written[%d] = %s, want %s", i, res.Written[i], want)
		}
	}

	gone := filepath.Join(home, "layouts", "satelle-board.json")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	res, err = Refresh(home, sat)
	if err != nil || len(res.Written) != 0 || len(res.Kept) != 1 || res.Kept[0].Path != gone || res.Kept[0].Reason != ReasonMissing {
		t.Fatalf("refresh with a removed board layout = %+v, %v", res, err)
	}
	if _, err := os.Stat(gone); err == nil {
		t.Error("refresh put back a board layout removed outside satelle")
	}
}
