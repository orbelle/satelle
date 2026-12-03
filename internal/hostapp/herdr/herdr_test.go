package herdr

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/bobmcallan/satelle/internal/substratetest"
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
	if got := strings.Join(rels, ","); got != "mods/satelle/main.js,mods/satelle/mod.json,layouts/satelle.json,layouts/satelle.svg,"+
		"layouts/satelle-board-top.json,layouts/satelle-board-top.svg,layouts/satelle-board-bottom.json,layouts/satelle-board-bottom.svg" {
		t.Fatalf("shipped files = %s", got)
	}
	previews := map[string]string{
		"layouts/satelle.json":              "layouts/satelle.svg",
		"layouts/satelle-board-top.json":    "layouts/satelle-board-top.svg",
		"layouts/satelle-board-bottom.json": "layouts/satelle-board-bottom.svg",
	}
	for layout, preview := range previews {
		root := parseLayout(t, layout, bodies[layout])
		if root["preview"] != preview {
			t.Errorf("%s preview = %v, want %s", layout, root["preview"], preview)
		}
		stories, _ := layoutNode(t, root, "stories")
		if c, _ := stories["content"].(map[string]any); c["mod"] != "satelle" {
			t.Errorf("%s stories content = %v", layout, stories["content"])
		}
	}
	svgs := []string{"layouts/satelle.svg", "layouts/satelle-board-top.svg", "layouts/satelle-board-bottom.svg"}
	for i, a := range svgs {
		for _, b := range svgs[i+1:] {
			if bytes.Equal(bodies[a], bodies[b]) {
				t.Errorf("%s and %s are one preview image", a, b)
			}
		}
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
	if err != nil || len(res.Written) != 7 || len(res.Kept) != 1 || res.Kept[0].Path != taken {
		t.Fatalf("install over a taken name = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(taken); string(b) != "someone else's" {
		t.Fatal("install replaced a taken name satelle never wrote")
	}
	if res, _ = Install(home, sat, true); len(res.Written) != 1 || len(res.Current) != 7 {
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
	work := map[string]string{
		"layouts/satelle-board-top.json":    "tabs,stories-toolbar,work-body,status,satelle-watch",
		"layouts/satelle-board-bottom.json": "tabs,work-body,stories-toolbar,status,satelle-watch",
	}
	for _, layout := range []string{"layouts/satelle.json", "layouts/satelle-board-top.json", "layouts/satelle-board-bottom.json"} {
		t.Run(layout, func(t *testing.T) {
			root := parseLayout(t, layout, bodies[layout])
			if n := countID(root, "stories"); n != 1 {
				t.Fatalf("%d stories nodes, want 1", n)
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
			if parent["id"] != "work-body" || strings.Join(childIDs(parent), ",") != "main,stories,panel" {
				t.Errorf("stories under %v among %v, want the list on the right of the panes", parent["id"], childIDs(parent))
			}
			props, hasProps := stories["content"].(map[string]any)["props"].(map[string]any)
			watch, _ := layoutNode(t, root, "satelle-watch")
			if watch == nil {
				t.Fatal("no satelle-watch block")
			}
			wp, _ := watch["content"].(map[string]any)["props"].(map[string]any)
			if layout == "layouts/satelle.json" {
				if hasProps {
					t.Errorf("list: stories carries props %v", props)
				}
				if wp["watch"] != "stories" {
					t.Errorf("satelle-watch props = %v", wp)
				}
				if countID(root, "stories-toolbar") != 0 {
					t.Error("list: carries a toolbar")
				}
				if n := panelBlocks(root); n != 1 {
					t.Errorf("%d stories panel blocks, want 1", n)
				}
				return
			}
			if !hasProps || props["board"] != true {
				t.Errorf("board: stories props = %v", props)
			}
			if got, _ := json.Marshal(wp["watch"]); string(got) != `["stories","stories-toolbar"]` {
				t.Errorf("satelle-watch watch = %s, want both blocks", got)
			}
			if n := countID(root, "stories-toolbar"); n != 1 {
				t.Fatalf("%d stories-toolbar nodes, want 1", n)
			}
			bar, barParent := layoutNode(t, root, "stories-toolbar")
			if tp, _ := bar["content"].(map[string]any)["props"].(map[string]any); bar["content"].(map[string]any)["mod"] != "satelle" || tp["toolbar"] != true {
				t.Errorf("toolbar content = %v", bar["content"])
			}
			if barParent["id"] != "work" || strings.Join(childIDs(barParent), ",") != work[layout] {
				t.Errorf("toolbar under %v among %v, want %s", barParent["id"], childIDs(barParent), work[layout])
			}
			if n := panelBlocks(root); n != 2 {
				t.Errorf("%d panel blocks, want the list and the toolbar", n)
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
	if err != nil || len(res.Written) != 8 || len(res.Kept) != 0 {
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
	if err != nil || len(rec.Homes[homeKey(home)]) != 8 {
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
	board := []string{"layouts/satelle-board-top.json", "layouts/satelle-board-top.svg"}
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

	gone := filepath.Join(home, "layouts", "satelle-board-top.json")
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

func retiredRecord(t *testing.T, home, sat string, bodies map[string]string) {
	t.Helper()
	if _, err := Install(home, sat, false); err != nil {
		t.Fatal(err)
	}
	rec, err := loadRecord(sat)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range retired {
		old := []byte("v1.0.222 " + rel)
		write(t, filepath.Join(home, filepath.FromSlash(rel)), old)
		rec.Homes[homeKey(home)][rel] = sum(old)
		if b, ok := bodies[rel]; ok {
			write(t, filepath.Join(home, filepath.FromSlash(rel)), []byte(b))
		}
	}
	if err := saveRecord(sat, rec); err != nil {
		t.Fatal(err)
	}
}

func TestInstallRetiresTheOldBoardLook(t *testing.T) {
	paths := func(home string) []string {
		var out []string
		for _, rel := range retired {
			out = append(out, filepath.Join(homeKey(home), filepath.FromSlash(rel)))
		}
		return out
	}
	gone := func(t *testing.T, home, sat string, res Result) {
		t.Helper()
		if strings.Join(res.Removed, ",") != strings.Join(paths(home), ",") {
			t.Errorf("removed = %v, want %v", res.Removed, paths(home))
		}
		for _, p := range paths(home) {
			if _, err := os.Stat(p); err == nil {
				t.Errorf("%s is still there", p)
			}
		}
		rec, _ := loadRecord(sat)
		for _, rel := range retired {
			if _, ok := rec.Homes[homeKey(home)][rel]; ok {
				t.Errorf("the record still holds %s", rel)
			}
		}
	}
	for name, apply := range map[string]func(home, sat string) (Result, error){
		"install": func(home, sat string) (Result, error) { return Install(home, sat, false) },
		"refresh": Refresh,
	} {
		t.Run(name+" removes an unchanged one", func(t *testing.T) {
			home, sat := t.TempDir(), t.TempDir()
			retiredRecord(t, home, sat, nil)
			res, err := apply(home, sat)
			if err != nil || len(res.Kept) != 0 {
				t.Fatalf("%s = %+v, %v", name, res, err)
			}
			gone(t, home, sat, res)
			if res, _ = apply(home, sat); len(res.Removed) != 0 {
				t.Errorf("a second %s removed %v", name, res.Removed)
			}
		})
	}
	t.Run("a changed one is left until --force", func(t *testing.T) {
		home, sat := t.TempDir(), t.TempDir()
		retiredRecord(t, home, sat, map[string]string{"layouts/satelle-board.json": "hand edited"})
		edited := filepath.Join(homeKey(home), "layouts", "satelle-board.json")
		for _, apply := range []func() (Result, error){func() (Result, error) { return Install(home, sat, false) }, func() (Result, error) { return Refresh(home, sat) }} {
			res, err := apply()
			if err != nil || len(res.Kept) != 1 || res.Kept[0] != (Kept{edited, ReasonRetired}) {
				t.Fatalf("result = %+v, %v; want the edited board layout kept as retired", res, err)
			}
			if b, _ := os.ReadFile(edited); string(b) != "hand edited" {
				t.Fatal("the edited board layout was touched")
			}
		}
		res, err := Install(home, sat, true)
		if err != nil || len(res.Removed) != 1 || res.Removed[0] != edited {
			t.Fatalf("install --force = %+v, %v", res, err)
		}
		if _, err := os.Stat(edited); err == nil {
			t.Error("install --force left the edited board layout")
		}
	})
	t.Run("one satelle never wrote is untouched", func(t *testing.T) {
		home, sat := t.TempDir(), t.TempDir()
		theirs := filepath.Join(home, "layouts", "satelle-board.json")
		write(t, theirs, []byte("someone else's"))
		for _, force := range []bool{false, true} {
			res, err := Install(home, sat, force)
			if err != nil || len(res.Removed) != 0 || len(res.Kept) != 0 {
				t.Fatalf("install force=%v = %+v, %v", force, res, err)
			}
		}
		if b, _ := os.ReadFile(theirs); string(b) != "someone else's" {
			t.Error("install touched a satelle-board.json satelle never wrote")
		}
	})
}

func stringLiterals(src string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`"((?:[^"\\\n]|\\.)*)"|'((?:[^'\\\n]|\\.)*)'`).FindAllStringSubmatch(src, -1) {
		out = append(out, m[1]+m[2])
	}
	for _, m := range regexp.MustCompile("`([^`]*)`").FindAllStringSubmatch(src, -1) {
		for _, part := range regexp.MustCompile(`\$\{[^}]*\}`).Split(m[1], -1) {
			out = append(out, part)
		}
	}
	return out
}

func TestEmbeddedPanelNamesNoStateOrPhase(t *testing.T) {
	flows := substratetest.Glob(t, ".satelle/workflows/*.toml")
	if len(flows) == 0 {
		t.Fatal("no workflow files")
	}
	names := map[string]string{"design": "a panel fixture phase", "build": "a panel fixture phase", "ship": "a panel fixture phase"}
	for _, f := range flows {
		var w struct {
			States map[string]any `toml:"states"`
		}
		if _, err := toml.DecodeFile(f, &w); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for name := range w.States {
			names[name] = "a state in " + filepath.Base(f)
		}
	}
	if len(names) < 6 {
		t.Fatalf("read only %v from the workflow files", names)
	}
	main := string(Files()[0].Body)
	for _, lit := range stringLiterals(main) {
		if why, ok := names[lit]; ok {
			t.Errorf("embedded main.js writes %q, %s", lit, why)
		}
	}
}
