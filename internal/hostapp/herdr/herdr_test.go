package herdr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
	if got := strings.Join(rels, ","); got != "mods/satelle/main.js,mods/satelle/mod.json,layouts/satelle.json,layouts/satelle.svg" {
		t.Fatalf("shipped files = %s, want the mod and the one satelle look", got)
	}
	root := parseLayout(t, "layouts/satelle.json", bodies["layouts/satelle.json"])
	if root["preview"] != "layouts/satelle.svg" {
		t.Errorf("layouts/satelle.json preview = %v, want layouts/satelle.svg", root["preview"])
	}
	stories, _ := layoutNode(t, root, "stories")
	if c, _ := stories["content"].(map[string]any); c["mod"] != "satelle" {
		t.Errorf("stories content = %v", stories["content"])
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
	if err != nil || len(res.Written) != 3 || len(res.Kept) != 1 || res.Kept[0].Path != taken {
		t.Fatalf("install over a taken name = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(taken); string(b) != "someone else's" {
		t.Fatal("install replaced a taken name satelle never wrote")
	}
	if res, _ = Install(home, sat, true); len(res.Written) != 1 || len(res.Current) != 3 {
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
	if !strings.Contains(main, `"--wait"`) || !strings.Contains(main, "cx.timer.every(20000, (cx) => this.tick(cx))") {
		t.Error("the Stories tab does not wait on story board --wait from its 20s tick")
	}
	tick := strings.Index(main, "  tick(cx) {")
	if tick < 0 || !strings.Contains(main[tick:tick+strings.Index(main[tick:], "\n  }\n")], "this.loadVersion(") {
		t.Error("tick does not call this.loadVersion, so the footer would stop refreshing while the list waits")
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
	root := parseLayout(t, "layouts/satelle.json", bodies["layouts/satelle.json"])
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
	if parent["id"] != "sheet" || strings.Join(childIDs(parent), ",") != "main,stories,panel" {
		t.Errorf("stories under %v among %v, want the list in the sheet on the right of the panes", parent["id"], childIDs(parent))
	}
	if props, _ := stories["content"].(map[string]any)["props"].(map[string]any); props["board"] != true || props["toolbar"] != nil {
		t.Errorf("stories props = %v, want board and no toolbar", props)
	}
	if n := countID(root, "stories-toolbar"); n != 0 {
		t.Errorf("%d stories-toolbar nodes, want none: the stories panel holds the phases", n)
	}
	if n := toolbarProps(root); n != 0 {
		t.Errorf("%d blocks carry a toolbar prop, want none", n)
	}
	work, _ := layoutNode(t, root, "work")
	if want := "tabs,work-body,work-bottom,satelle-watch"; work == nil || strings.Join(childIDs(work), ",") != want {
		t.Errorf("work children = %v, want %s", childIDs(work), want)
	}
	watch, _ := layoutNode(t, root, "satelle-watch")
	if watch == nil {
		t.Fatal("no satelle-watch block")
	}
	wp, _ := watch["content"].(map[string]any)["props"].(map[string]any)
	if got, _ := json.Marshal(wp["watch"]); string(got) != `["stories"]` {
		t.Errorf("satelle-watch watch = %s, want the stories panel", got)
	}
	if n := panelBlocks(root); n != 1 {
		t.Errorf("%d panel blocks, want the one stories panel", n)
	}
}

func toolbarProps(n map[string]any) int {
	c := 0
	if content, _ := n["content"].(map[string]any); content != nil {
		if props, _ := content["props"].(map[string]any); props["toolbar"] != nil {
			c++
		}
	}
	kids, _ := n["children"].([]any)
	for _, k := range kids {
		c += toolbarProps(k.(map[string]any))
	}
	return c
}

func shippedLook(t *testing.T) []byte {
	t.Helper()
	for _, f := range Files() {
		if f.Rel == "layouts/satelle.json" {
			return f.Body
		}
	}
	t.Fatal("no shipped layouts/satelle.json")
	return nil
}

func TestInstallAndRefreshReplaceTheOlderLooks(t *testing.T) {
	shipped := shippedLook(t)
	runners := []struct {
		name string
		run  func(home, sat string) (Result, error)
	}{
		{"install", func(home, sat string) (Result, error) { return Install(home, sat, false) }},
		{"refresh", Refresh},
	}
	for _, fx := range []struct {
		file   string
		guards []string
	}{
		{"satelle-v1.0.228.json", []string{`"stories-toolbar"`}},
		{"satelle-v1.0.282.json", []string{`"workspace-status"`, `"0.1.16"`}},
	} {
		old, err := os.ReadFile(filepath.Join("testdata", fx.file))
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range fx.guards {
			if !bytes.Contains(old, []byte(g)) {
				t.Fatalf("the %s fixture lacks %s, so it is not the older look", fx.file, g)
			}
		}
		if bytes.Equal(old, shipped) {
			t.Fatalf("the %s fixture is the shipped look", fx.file)
		}
		setup := func(t *testing.T, body []byte) (home, sat, p string) {
			t.Helper()
			home, sat = t.TempDir(), t.TempDir()
			if _, err := Install(home, sat, false); err != nil {
				t.Fatal(err)
			}
			rec, err := loadRecord(sat)
			if err != nil {
				t.Fatal(err)
			}
			p = filepath.Join(homeKey(home), "layouts", "satelle.json")
			rec.Homes[homeKey(home)]["layouts/satelle.json"] = sum(old)
			if err := saveRecord(sat, rec); err != nil {
				t.Fatal(err)
			}
			write(t, p, body)
			return home, sat, p
		}
		for _, r := range runners {
			t.Run(fx.file+"/"+r.name+"/unchanged is replaced", func(t *testing.T) {
				home, sat, p := setup(t, old)
				res, err := r.run(home, sat)
				if err != nil || len(res.Kept) != 0 || len(res.Written) != 1 || res.Written[0] != p {
					t.Fatalf("%s = %+v, %v; want the older look rewritten", r.name, res, err)
				}
				if b, _ := os.ReadFile(p); !bytes.Equal(b, shipped) {
					t.Error("the layout is not the shipped look")
				}
			})
			t.Run(fx.file+"/"+r.name+"/changed is left and named", func(t *testing.T) {
				edited := append(bytes.Clone(old), []byte("\n")...)
				home, sat, p := setup(t, edited)
				res, err := r.run(home, sat)
				if err != nil || len(res.Written) != 0 || len(res.Kept) != 1 || res.Kept[0] != (Kept{p, ReasonChanged}) {
					t.Fatalf("%s = %+v, %v; want the edited look kept as changed", r.name, res, err)
				}
				if b, _ := os.ReadFile(p); !bytes.Equal(b, edited) {
					t.Fatalf("%s touched the edited look", r.name)
				}
				if res, err = Install(home, sat, true); err != nil || len(res.Written) != 1 || res.Written[0] != p {
					t.Fatalf("install --force = %+v, %v", res, err)
				}
				if b, _ := os.ReadFile(p); !bytes.Equal(b, shipped) {
					t.Error("install --force did not write the shipped look")
				}
			})
		}
	}
}

func herdrMain(t *testing.T) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "herdr-main-0.1.21.json"))
	if err != nil {
		t.Fatal(err)
	}
	return parseLayout(t, "herdr-main-0.1.21.json", b)
}

func atLeast(v, min string) bool {
	a, b := strings.Split(v, "."), strings.Split(min, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			if _, err := fmt.Sscan(a[i], &x); err != nil {
				return false
			}
		}
		if i < len(b) {
			fmt.Sscan(b[i], &y)
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func TestAtLeast(t *testing.T) {
	for _, c := range []struct {
		v    string
		want bool
	}{{"0.1.21", true}, {"0.1.22", true}, {"0.2", true}, {"1.0.0", true}, {"0.1.20", false}, {"0.1.16", false}, {"0.1", false}, {"x", false}} {
		if got := atLeast(c.v, "0.1.21"); got != c.want {
			t.Errorf("atLeast(%q, 0.1.21) = %v, want %v", c.v, got, c.want)
		}
	}
}

func mods(n any) map[string]bool {
	out := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if s, ok := c.(string); ok && k == "mod" {
					out[s] = true
				}
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

func withoutChild(t *testing.T, root map[string]any, parent, child string) {
	t.Helper()
	p := root
	if root["id"] != parent {
		p, _ = layoutNode(t, root, parent)
	}
	if p == nil {
		t.Fatalf("no %s node", parent)
	}
	var kept []any
	for _, k := range p["children"].([]any) {
		if k.(map[string]any)["id"] != child {
			kept = append(kept, k)
		}
	}
	p["children"] = kept
}

func TestLookIsHerdrMainWithTheStoriesPanel(t *testing.T) {
	main := herdrMain(t)
	look := parseLayout(t, "layouts/satelle.json", shippedLook(t))

	from, _ := look["cloned_from"].(map[string]any)
	if v, _ := from["version"].(string); from["name"] != "main" || !atLeast(v, "0.1.21") {
		t.Errorf("cloned_from = %v, want main 0.1.21 or later", look["cloned_from"])
	}
	if !reflect.DeepEqual(look["options"], main["options"]) {
		t.Error("options differ from herdr main's Settings > Look options")
	}
	for _, id := range []string{"sidebar-top", "spaces", "agents", "sidebar-footer", "tabs", "main", "panel"} {
		got, _ := layoutNode(t, look, id)
		want, _ := layoutNode(t, main, id)
		if want == nil {
			t.Fatalf("herdr main has no %s block", id)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s differs from herdr main's", id)
		}
	}

	stories, parent := layoutNode(t, look, "stories")
	if stories == nil || parent["id"] != "sheet" || strings.Join(childIDs(parent), ",") != "main,stories,panel" {
		t.Errorf("stories under %v among %v, want sheet main,stories,panel", parent["id"], childIDs(parent))
	} else if got, _ := json.Marshal(stories["content"]); string(got) != `{"mod":"satelle","props":{"board":true}}` {
		t.Errorf("stories content = %s", got)
	}
	watch, _ := layoutNode(t, look, "satelle-watch")
	if watch == nil {
		t.Fatal("no satelle-watch block")
	}
	if got, _ := json.Marshal(watch["content"]); string(got) != `{"mod":"satelle","props":{"watch":["stories"]}}` {
		t.Errorf("satelle-watch content = %s", got)
	}

	for m := range mods(look) {
		switch m {
		case "workspace-chrome", "spaces", "agents", "tabs", "pane", "workspace-status":
			t.Errorf("the look uses the older mod %s", m)
		}
	}
	if n := countID(look, "status"); n != 0 {
		t.Errorf("%d status blocks, want none", n)
	}

	rest := parseLayout(t, "layouts/satelle.json", shippedLook(t))
	delete(rest, "cloned_from")
	rest["preview"] = main["preview"]
	withoutChild(t, rest, "sheet", "stories")
	withoutChild(t, rest, "work", "satelle-watch")
	if !reflect.DeepEqual(rest, main) {
		a, _ := json.MarshalIndent(rest, "", "  ")
		b, _ := json.MarshalIndent(main, "", "  ")
		t.Errorf("the look without the stories panel is not herdr main:\n%s\nwant\n%s", a, b)
	}
}

func TestLookNamesOnlyHerdrMainModsAndSatelle(t *testing.T) {
	ours := mods(herdrMain(t))
	if want := map[string]bool{"sheet-side": true, "sheet-tabs": true, "sheet-pane": true, "files": true, "changes": true}; !reflect.DeepEqual(ours, want) {
		t.Fatalf("herdr main names mods %v, want %v", ours, want)
	}
	look := mods(parseLayout(t, "layouts/satelle.json", shippedLook(t)))
	for m := range look {
		if !ours[m] && m != "satelle" {
			t.Errorf("the look names mod %s, which herdr main does not", m)
		}
	}
	if !look["satelle"] {
		t.Error("the look does not name satelle's own mod")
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
	if err != nil || len(res.Written) != 4 || len(res.Kept) != 0 {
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
	if err != nil || len(rec.Homes[homeKey(home)]) != 4 {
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
	board := []string{"layouts/satelle.json", "layouts/satelle.svg"}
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
		t.Fatalf("refresh of a record without the look = %+v, %v", res, err)
	}
	for i, rel := range board {
		if want := filepath.Join(key, filepath.FromSlash(rel)); res.Written[i] != want {
			t.Errorf("written[%d] = %s, want %s", i, res.Written[i], want)
		}
	}

	gone := filepath.Join(home, "layouts", "satelle.json")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	res, err = Refresh(home, sat)
	if err != nil || len(res.Written) != 0 || len(res.Kept) != 1 || res.Kept[0].Path != gone || res.Kept[0].Reason != ReasonMissing {
		t.Fatalf("refresh with a removed look = %+v, %v", res, err)
	}
	if _, err := os.Stat(gone); err == nil {
		t.Error("refresh put back a look removed outside satelle")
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

func TestInstallRetiresTheOldBoardLooks(t *testing.T) {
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
	for _, rel := range []string{"layouts/satelle-board.json", "layouts/satelle-board-top.json", "layouts/satelle-board-bottom.svg"} {
		t.Run("a changed "+rel+" is left until --force", func(t *testing.T) {
			home, sat := t.TempDir(), t.TempDir()
			retiredRecord(t, home, sat, map[string]string{rel: "hand edited"})
			edited := filepath.Join(homeKey(home), filepath.FromSlash(rel))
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
	}
	t.Run("one satelle never wrote is untouched", func(t *testing.T) {
		home, sat := t.TempDir(), t.TempDir()
		var theirs []string
		for _, rel := range []string{"layouts/satelle-board.json", "layouts/satelle-board-top.json"} {
			p := filepath.Join(home, filepath.FromSlash(rel))
			write(t, p, []byte("someone else's"))
			theirs = append(theirs, p)
		}
		for _, force := range []bool{false, true} {
			res, err := Install(home, sat, force)
			if err != nil || len(res.Removed) != 0 || len(res.Kept) != 0 {
				t.Fatalf("install force=%v = %+v, %v", force, res, err)
			}
		}
		for _, p := range theirs {
			if b, _ := os.ReadFile(p); string(b) != "someone else's" {
				t.Errorf("install touched %s, which satelle never wrote", p)
			}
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
	names := map[string]string{}
	for _, n := range []string{"design", "build", "ship", "queue", "plan", "release", "approved", "shipped", "park"} {
		names[n] = "a panel fixture phase or state"
	}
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
	switchValues := []string{"active", "open", "all"}
	for _, mode := range switchValues {
		delete(names, mode)
	}
	main := string(Files()[0].Body)
	if m := statusLiteralCompare(main); m != "" {
		t.Errorf("embedded main.js compares a status with a literal (%q); it reads the start and terminal marks", m)
	}
	for _, lit := range stringLiterals(main) {
		if why, ok := names[lit]; ok {
			t.Errorf("embedded main.js writes %q, %s", lit, why)
		}
	}
}

var (
	statusLiteral = regexp.MustCompile(`status\s*[!=]==?\s*["'\x60]`)
	typeCheck     = regexp.MustCompile(`typeof\s+[\w.$\[\]]+\s*[!=]==?\s*["'\x60][a-z]+["'\x60]`)
)

func statusLiteralCompare(src string) string {
	return statusLiteral.FindString(typeCheck.ReplaceAllString(src, ""))
}

func TestStatusLiteralCompareAllowsATypeCheck(t *testing.T) {
	for src, want := range map[string]bool{
		`typeof row.status === "string"`:                false,
		`typeof row.status !== 'string'`:                false,
		`row.status === "done"`:                         true,
		`row.status !== 'cancelled'`:                    true,
		`typeof x === "string" && row.status == "open"`: true,
	} {
		if got := statusLiteralCompare(src) != ""; got != want {
			t.Errorf("statusLiteralCompare(%q) found a compare: %v, want %v", src, got, want)
		}
	}
}

func TestEmbeddedPanelReadsNoToolbar(t *testing.T) {
	main := string(Files()[0].Body)
	if regexp.MustCompile(`(?i)toolbar`).MatchString(main) {
		t.Error("embedded main.js still names a toolbar; the stories panel holds the phase groups")
	}
	for _, want := range []string{`"grouped"`, `"working"`, `"view:"`, `"folded:"`, `"mine:"`, `"empty:"`, `"byrepo:"`} {
		if !strings.Contains(main, want) {
			t.Errorf("embedded main.js lacks %s", want)
		}
	}
}

func TestEmbeddedPanelKeepsNoStateInLocalStorage(t *testing.T) {
	main := string(Files()[0].Body)
	if strings.Contains(main, "localStorage") {
		t.Error("embedded main.js uses localStorage, which herdr scopes per mod and props, so the state would not follow the space across copies")
	}
	if !strings.Contains(main, "setShared(") {
		t.Error("embedded main.js does not write its state through herdr's setShared")
	}
}

func TestEmbeddedPanelWritesNoColourLiteral(t *testing.T) {
	main := string(Files()[0].Body)
	hex := regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)
	fn := regexp.MustCompile(`(?i)\b(rgba?|hsla?)\(`)
	for _, lit := range stringLiterals(main) {
		if hex.MatchString(lit) || fn.MatchString(lit) {
			t.Errorf("embedded main.js writes colour literal %q; colours come from theme() tokens", lit)
		}
	}
	for _, m := range regexp.MustCompile(`0x[0-9a-fA-F]{6,8}\b`).FindAllString(main, -1) {
		t.Errorf("embedded main.js writes colour number %s; colours come from theme() tokens", m)
	}
}

func TestEmbeddedPanelWritesOnlyAsThePerson(t *testing.T) {
	main := string(Files()[0].Body)
	for _, want := range []string{`"-u", "SATELLE_SESSION"`, `["request", "answer"]`, `["request", "note"]`, `["request", "list", "--json"]`} {
		if !strings.Contains(main, want) {
			t.Errorf("embedded main.js lacks %s", want)
		}
	}
	for _, write := range []string{`"attach"`, `"move"`, `"append"`, `"withdraw"`} {
		if strings.Contains(main, write) {
			t.Errorf("embedded main.js names the write verb %s; its only writes are satelle request answer and note", write)
		}
	}
	if n := strings.Count(main, "open_url("); n != 1 {
		t.Errorf("embedded main.js calls open_url %d times, want once, behind browserLink", n)
	}
}
