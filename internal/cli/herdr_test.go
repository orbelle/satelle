package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hostapp/herdr"
)

func isolateHerdr(t *testing.T, create bool) string {
	t.Helper()
	isolate(t)
	user := os.Getenv("HOME")
	t.Setenv("USERPROFILE", user)
	t.Setenv(herdr.EnvHome, "")
	home := filepath.Join(user, ".config", "herdr-app")
	if create {
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			got[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		got[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func panelPath(home, rel string) string { return filepath.Join(home, filepath.FromSlash(rel)) }

func assertShipped(t *testing.T, home string, skip ...string) {
	t.Helper()
	for _, f := range herdr.Files() {
		if contains(skip, f.Rel) {
			continue
		}
		b, err := os.ReadFile(panelPath(home, f.Rel))
		if err != nil || !bytes.Equal(b, f.Body) {
			t.Errorf("%s is not the shipped content (%v)", f.Rel, err)
		}
	}
}

func ageInstall(t *testing.T, home string) {
	t.Helper()
	recPath := filepath.Join(config.GlobalDir(), herdr.RecordName)
	var rec map[string]json.RawMessage
	var homes map[string]map[string]string
	b, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rec["homes"], &homes); err != nil {
		t.Fatal(err)
	}
	entry := homes[filepath.Clean(home)]
	if entry == nil {
		t.Fatalf("no record for %s in %s", home, b)
	}
	for _, f := range herdr.Files() {
		old := []byte("older satelle " + f.Rel)
		if err := os.WriteFile(panelPath(home, f.Rel), old, 0o644); err != nil {
			t.Fatal(err)
		}
		s := sha256.Sum256(old)
		entry[f.Rel] = hex.EncodeToString(s[:])
	}
	rec["homes"], _ = json.Marshal(homes)
	out, _ := json.Marshal(rec)
	if err := os.WriteFile(recPath, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHerdrInstallWritesTheOneLook(t *testing.T) {
	home := isolateHerdr(t, true)
	write := func(rel, body string) {
		if err := os.MkdirAll(filepath.Dir(panelPath(home, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(panelPath(home, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("settings.json", `{"theme":"x"}`)
	write("mods/files/main.js", "herdr's own")
	before := snapshot(t, home)
	out := must(t, "herdr", "install")
	assertShipped(t, home)
	after := snapshot(t, home)
	for k, v := range before {
		if after[k] != v {
			t.Errorf("install changed %s", k)
		}
		delete(after, k)
	}
	want := map[string]bool{"mods/satelle/": true, "layouts/": true}
	for _, f := range herdr.Files() {
		want[filepath.FromSlash(f.Rel)] = true
		if !strings.Contains(out, "wrote "+panelPath(home, f.Rel)+"\n") {
			t.Errorf("install output does not name %s:\n%s", f.Rel, out)
		}
	}
	for k := range after {
		if !want[filepath.ToSlash(k)] && !want[k] {
			t.Errorf("install created %s", k)
		}
	}
	if len(after) != len(want) {
		var added []string
		for k := range after {
			added = append(added, k)
		}
		t.Errorf("install added %v, want %v", added, want)
	}
	if n := len(herdr.Files()); n != 4 {
		t.Errorf("install ships %d files, want 4", n)
	}
	if n := strings.Count(out, "wrote "); n != 4 {
		t.Errorf("install wrote %d files, want 4:\n%s", n, out)
	}
	for _, rel := range []string{"layouts/satelle-board-top.json", "layouts/satelle-board-top.svg", "layouts/satelle-board-bottom.json", "layouts/satelle-board-bottom.svg"} {
		if _, err := os.Stat(panelPath(home, rel)); err == nil {
			t.Errorf("install wrote the retired %s", rel)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "placement") {
			t.Errorf("install printed a placement line: %s", line)
		}
	}

	again := must(t, "herdr", "install")
	for _, f := range herdr.Files() {
		if !strings.Contains(again, "current "+panelPath(home, f.Rel)+"\n") {
			t.Errorf("second install does not name %s current:\n%s", f.Rel, again)
		}
	}
	look := panelPath(home, "layouts/satelle.json")
	write("layouts/satelle.json", "hand edited")
	left := must(t, "herdr", "install")
	if !strings.Contains(left, "left "+look+": changed outside satelle; 'satelle herdr install --force' replaces it\n") {
		t.Errorf("install does not name the edited look:\n%s", left)
	}
}

func recordRetiredBoard(t *testing.T, home string, rels []string, edited string) []string {
	t.Helper()
	recPath := filepath.Join(config.GlobalDir(), herdr.RecordName)
	var rec map[string]map[string]map[string]string
	b, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, rel := range rels {
		old := []byte("an earlier install's " + rel)
		p := panelPath(home, rel)
		if err := os.WriteFile(p, old, 0o644); err != nil {
			t.Fatal(err)
		}
		s := sha256.Sum256(old)
		rec["homes"][filepath.Clean(home)][rel] = hex.EncodeToString(s[:])
		paths = append(paths, p)
	}
	if edited != "" {
		if err := os.WriteFile(paths[0], []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := json.Marshal(rec)
	if err := os.WriteFile(recPath, out, 0o644); err != nil {
		t.Fatal(err)
	}
	return paths
}

func TestHerdrInstallRemovesTheRetiredBoardLooks(t *testing.T) {
	for release, rels := range map[string][]string{
		"v1.0.223": {"layouts/satelle-board-top.json", "layouts/satelle-board-top.svg", "layouts/satelle-board-bottom.json", "layouts/satelle-board-bottom.svg"},
		"v1.0.222": {"layouts/satelle-board.json", "layouts/satelle-board.svg"},
	} {
		t.Run(release+"/install", func(t *testing.T) {
			home := isolateHerdr(t, true)
			must(t, "herdr", "install")
			paths := recordRetiredBoard(t, home, rels, "")
			out := must(t, "herdr", "install")
			for _, p := range paths {
				if !strings.Contains(out, "removed "+p+"\n") {
					t.Errorf("install does not name %s removed:\n%s", p, out)
				}
				if _, err := os.Stat(p); err == nil {
					t.Errorf("install left %s", p)
				}
			}
		})
		t.Run(release+"/refresh", func(t *testing.T) {
			home := isolateHerdr(t, true)
			must(t, "herdr", "install")
			paths := recordRetiredBoard(t, home, rels, "")
			out := must(t, "agents", "refresh")
			for _, p := range paths {
				if !strings.Contains(out, "herdr panel: removed "+p+"\n") {
					t.Errorf("refresh does not name %s removed:\n%s", p, out)
				}
				if _, err := os.Stat(p); err == nil {
					t.Errorf("refresh left %s", p)
				}
			}
		})
		t.Run(release+"/changed", func(t *testing.T) {
			home := isolateHerdr(t, true)
			must(t, "herdr", "install")
			paths := recordRetiredBoard(t, home, rels, "hand edited")
			out := must(t, "herdr", "install")
			if !strings.Contains(out, "left "+paths[0]+": changed outside satelle; satelle no longer ships it; 'satelle herdr install --force' removes it\n") {
				t.Errorf("install does not name the edited retired layout:\n%s", out)
			}
			for _, p := range paths[1:] {
				if !strings.Contains(out, "removed "+p+"\n") {
					t.Errorf("install does not name the unchanged %s removed:\n%s", p, out)
				}
			}
			if b, _ := os.ReadFile(paths[0]); string(b) != "hand edited" {
				t.Error("install touched an edited retired layout")
			}
			out = must(t, "herdr", "install", "--force")
			if !strings.Contains(out, "removed "+paths[0]+"\n") {
				t.Errorf("install --force does not remove the edited retired layout:\n%s", out)
			}
			if _, err := os.Stat(paths[0]); err == nil {
				t.Errorf("install --force left %s", paths[0])
			}
		})
	}
}

func TestHerdrRefreshUpdatesAnInstalledPanel(t *testing.T) {
	home := isolateHerdr(t, true)
	must(t, "herdr", "install")
	ageInstall(t, home)
	out := must(t, "agents", "refresh")
	assertShipped(t, home)
	for _, f := range herdr.Files() {
		if !strings.Contains(out, "refreshed herdr panel: "+panelPath(home, f.Rel)+"\n") {
			t.Errorf("refresh output does not name %s:\n%s", f.Rel, out)
		}
	}
}

func TestHerdrRefreshLeavesAMachineThatNeverAsked(t *testing.T) {
	home := isolateHerdr(t, true)
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, home)
	out := must(t, "agents", "refresh")
	fakeInstall(t, false)
	releaseServer(t, "v"+buildinfo.Version, nil, nil, "")
	out += must(t, "update")
	if after := snapshot(t, home); len(after) != len(before) {
		t.Errorf("refresh wrote into a herdr home that never asked: %v", after)
	}
	if _, err := os.Stat(filepath.Join(home, "mods", "satelle")); err == nil {
		t.Error("refresh created mods/satelle")
	}
	if strings.Contains(out, "herdr panel") {
		t.Errorf("refresh spoke of a panel never installed:\n%s", out)
	}
}

func TestHerdrChangedOutsideSatelleIsLeft(t *testing.T) {
	for _, layout := range []string{"layouts/satelle.json"} {
		for _, args := range [][]string{{"herdr", "install"}, {"agents", "refresh"}} {
			t.Run(layout+"/"+strings.Join(args, " "), func(t *testing.T) {
				changedOutsideIsLeft(t, layout, args)
			})
		}
	}
}

func changedOutsideIsLeft(t *testing.T, layout string, args []string) {
	t.Helper()
	home := isolateHerdr(t, true)
	must(t, "herdr", "install")
	ageInstall(t, home)
	edited := panelPath(home, layout)
	if err := os.WriteFile(edited, []byte("hand edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := must(t, args...)
	if b, _ := os.ReadFile(edited); string(b) != "hand edited" {
		t.Errorf("%v replaced a file changed outside satelle", args)
	}
	if !strings.Contains(out, "left "+edited+": changed outside satelle; 'satelle herdr install --force' replaces it") {
		t.Errorf("%v output does not name the edited file:\n%s", args, out)
	}
	assertShipped(t, home, layout)
	must(t, "herdr", "install", "--force")
	assertShipped(t, home)
}

func TestHerdrInstallRecordsANonDefaultHome(t *testing.T) {
	def := isolateHerdr(t, true)
	cfg := config.GlobalConfigPath()
	must(t, "herdr", "install")
	if b, err := os.ReadFile(cfg); err == nil {
		var m map[string]any
		if _, err := toml.Decode(string(b), &m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["herdr"]; ok || strings.Contains(string(b), "herdr") {
			t.Errorf("install at the default home wrote a herdr key:\n%s", b)
		}
	}
	settings := must(t, "settings")
	if !strings.Contains(settings, `herdr.home        ""  (in effect: `+def+")") {
		t.Errorf("settings does not show herdr's default in effect:\n%s", settings)
	}

	other := filepath.Join(t.TempDir(), "herdr")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(herdr.EnvHome, other)
	out := must(t, "herdr", "install")
	if !strings.Contains(out, `recorded herdr.home = "`+other+`"`) {
		t.Errorf("install did not report recording the home:\n%s", out)
	}
	g, err := config.LoadGlobal()
	if err != nil || g.Herdr.Home != other {
		t.Fatalf("herdr.home = %q (%v), want %s", g.Herdr.Home, err, other)
	}
	t.Setenv(herdr.EnvHome, "")
	ageInstall(t, other)
	if err := os.RemoveAll(filepath.Join(def, "mods")); err != nil {
		t.Fatal(err)
	}
	must(t, "agents", "refresh")
	assertShipped(t, other)
	if _, err := os.Stat(filepath.Join(def, "mods", "satelle")); err == nil {
		t.Error("refresh without the variable wrote to the default home")
	}
	if settings := must(t, "settings"); !strings.Contains(settings, `herdr.home        "`+other+`"`) {
		t.Errorf("settings does not show the recorded home:\n%s", settings)
	}
}

func TestHerdrInstallWithoutHome(t *testing.T) {
	home := isolateHerdr(t, false)
	out, err := run(t, "", "herdr", "install")
	if err == nil || ExitCodeOf(err) != ExitError {
		t.Fatalf("install without a home: %v\n%s", err, out)
	}
	if msg := err.Error(); !strings.Contains(msg, home) || !strings.Contains(msg, "satelle settings set herdr.home") {
		t.Errorf("refusal does not name the folder and the setting: %s", msg)
	}
	if _, err := os.Stat(home); err == nil {
		t.Error("install created herdr's home")
	}
	if _, err := os.Stat(filepath.Join(config.GlobalDir(), herdr.RecordName)); err == nil {
		t.Error("a refused install wrote a record")
	}
}

func TestHerdrInstallRefusesPlacement(t *testing.T) {
	for _, v := range []string{"tab", "bottom", "right", "left"} {
		t.Run(v, func(t *testing.T) {
			home := isolateHerdr(t, true)
			before := snapshot(t, home)
			out, err := run(t, "", "herdr", "install", "--placement", v)
			if err == nil || !strings.Contains(err.Error(), "unknown flag: --placement") {
				t.Fatalf("install --placement %s: %v\n%s", v, err, out)
			}
			if after := snapshot(t, home); len(after) != len(before) {
				t.Errorf("a refused install wrote into herdr's home: %v", after)
			}
			if _, err := os.Stat(filepath.Join(config.GlobalDir(), herdr.RecordName)); err == nil {
				t.Error("a refused install wrote a record")
			}
		})
	}
}

func TestHerdrRefreshDropsARecordedPlacement(t *testing.T) {
	for _, args := range [][]string{{"agents", "refresh"}, {"update"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			home := isolateHerdr(t, true)
			entry := map[string]string{}
			for _, rel := range []string{"mods/satelle/main.js", "mods/satelle/mod.json", "layouts/satelle.json", "layouts/satelle.svg"} {
				old := []byte("v1.0.217 bottom " + rel)
				if err := os.MkdirAll(filepath.Dir(panelPath(home, rel)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(panelPath(home, rel), old, 0o644); err != nil {
					t.Fatal(err)
				}
				s := sha256.Sum256(old)
				entry[rel] = hex.EncodeToString(s[:])
			}
			rec, _ := json.Marshal(map[string]any{
				"homes":      map[string]map[string]string{filepath.Clean(home): entry},
				"placements": map[string]string{filepath.Clean(home): "bottom"},
			})
			recPath := filepath.Join(config.GlobalDir(), herdr.RecordName)
			if err := os.MkdirAll(filepath.Dir(recPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(recPath, rec, 0o644); err != nil {
				t.Fatal(err)
			}
			if args[0] == "update" {
				fakeInstall(t, false)
				releaseServer(t, "v"+buildinfo.Version, nil, nil, "")
			}
			out := must(t, args...)
			assertShipped(t, home)
			for _, rel := range []string{"layouts/satelle.json"} {
				if !strings.Contains(out, "refreshed herdr panel: "+panelPath(home, rel)+"\n") {
					t.Errorf("%v did not refresh %s:\n%s", args, rel, out)
				}
			}
			if b, _ := os.ReadFile(recPath); strings.Contains(string(b), "placements") {
				t.Errorf("the record still holds the placement:\n%s", b)
			}
		})
	}
}

func TestHerdrHelpDescribesTheDetailView(t *testing.T) {
	isolate(t)
	out := strings.Join(strings.Fields(must(t, "herdr", "--help")), " ")
	for _, want := range []string{"opens its detail", "satelle story get", "attachment names", "recent ledger events",
		"Back returns to the list", "scroll position", "There is no copy button"} {
		if !strings.Contains(out, want) {
			t.Errorf("herdr --help lacks %q", want)
		}
	}
}

func TestHerdrHelpDescribesTheIDClick(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"herdr", "--help"}, {"herdr", "install", "--help"}, {"help", "agents"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"click on a story's id", "copies the id", "reads copied for a moment",
			"click anywhere else on the row opens its detail", "There is no copy button"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
		for _, old := range []string{"copy action", "never copies"} {
			if strings.Contains(out, old) {
				t.Errorf("%v still says %q", args, old)
			}
		}
	}
}

func TestHerdrHelpStatesWhenThePanelShows(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"herdr", "--help"}, {"herdr", "install", "--help"}, {"help", "agents"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"shows the focused folder's project while that folder is governed or mapped",
			"and is empty otherwise", "in a folder nothing governs or maps", "one line says the folder is not a satelle project",
			"hides only in a space that has not shown a project yet"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
		for _, stale := range []string{"keeps the last project", "kept project"} {
			if strings.Contains(out, stale) {
				t.Errorf("%v still says the panel keeps a project: %q", args, stale)
			}
		}
		if strings.Contains(out, "shows it only while the focused folder") {
			t.Errorf("%v still says the panel shows only while the focused folder is governed", args)
		}
	}
}

func TestHelpStatesTheActiveRule(t *testing.T) {
	isolate(t)
	const rule = "active hides a story in a terminal state, and a story in its workflow's start state unless its working list is non-empty; open hides a story in a terminal state; all shows every story. active and open also leave out a story whose workflow does not resolve, which is listed only under all, in the unresolved group"
	for _, args := range [][]string{
		{"herdr", "--help"}, {"herdr", "install", "--help"},
		{"story", "board", "--help"},
		{"help", "agents"}, {"help", "configuration"}, {"help", "workflows"},
	} {
		out := strings.ToLower(strings.Join(strings.Fields(must(t, args...)), " "))
		if !strings.Contains(out, rule) {
			t.Errorf("%v does not state the active rule %q", args, rule)
		}
		for _, want := range []string{"active and open run", "with --open, all with no filter", "show empty toggle, off by default",
			"the stories tab reads from one waiting satelle process at a time", "story board --json --wait <mark>"} {
			if !strings.Contains(strings.ReplaceAll(out, "`", ""), want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
		if args[0] == "story" && !strings.Contains(out, "--wait <mark>, with --json") {
			t.Errorf("%v does not name the waiting flag", args)
		}
		if strings.Contains(out, "hides the stories in their workflow's start state") {
			t.Errorf("%v still states the retired active rule", args)
		}
		for _, bad := range []string{"open hides only a story in a terminal state", "read that mark"} {
			if strings.Contains(out, bad) {
				t.Errorf("%v still says %q", args, bad)
			}
		}
	}
}

func TestHelpDescribesTheOneLook(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{
		{"herdr", "--help"}, {"herdr", "install", "--help"},
		{"help", "agents"}, {"help", "configuration"}, {"help", "workflows"},
		{"story", "board", "--help"},
	} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"satelle look", "stories panel", "grouped", "working", "newest updated first", "[2]", "count", "highlighted", "accent", "filter", "active, open or all",
			"start state", "terminal state", "--open", "satelle board top", "satelle board bottom", "retired",
			"mine switch", "off by default", "kept per space", "--mine", "satelle login",
			"Show Empty", "zero count muted", "only when it holds a story", "still lists every column",
			"Group By Repo", "each repository a top-level group", "in their phase groups when grouped is on"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
		lower := strings.ToLower(out)
		for _, bad := range []string{"--placement", "placement tab", "placement bottom", "placement right", "as a tab", "own herdr tab", "across the bottom", "placed right", "kanban",
			"three looks", "three layouts", "chooses one", "at the top or the bottom", "toolbar", "the active or all switch", "even when empty, with the count"} {
			if strings.Contains(lower, bad) {
				t.Errorf("%v still mentions %q", args, bad)
			}
		}
	}
}

func TestHerdrHelpNamesTheStandardLayout(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"herdr", "--help"}, {"herdr", "install", "--help"}, {"help", "agents"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		if !strings.Contains(out, "herdr's standard Herdr layout with the stories panel added") {
			t.Errorf("%v does not say the satelle look is herdr's standard Herdr layout with the stories panel added", args)
		}
		if strings.Contains(out, "workspace-status") {
			t.Errorf("%v still names the workspace-status mod", args)
		}
		if n, m := strings.Count(out, "status row"), strings.Count(out, "with its status row"); n != m {
			t.Errorf("%v names a status row %d times outside the earlier look's replacement", args, n-m)
		}
	}
}

func TestHerdrHelpDescribesTheApprovalsTab(t *testing.T) {
	isolate(t)
	out := strings.Join(strings.Fields(must(t, "herdr", "--help")), " ")
	for _, want := range []string{"Approvals tab", "waiting on you", "everyone", "--mine", "count of open requests", "r and every 60 seconds",
		"satelle request list", "satelle request answer", "satelle request note", "SATELLE_SESSION", "as the signed-in person",
		"Open in browser", "req_<hex>", "stale", "30 minutes",
		"laid out like a story row", "status badge and the request id", "the state the story was in", "or the story title",
		"waiting on you (N)", "everyone (M)", "The header shows the title Approvals, a count badge", "settled lines", "banner",
		"j/k", "e toggle", "one row is open at a time", "satelle request list --mine",
		"active or all switch beside them", "settled lines only under all",
		"expands it to its card", "the option chosen with its label", "how (its proof)", "change button", "not yet actioned", "offers no change",
		"question on its own row", "each option as its own block", "header row", "Option A", "recommended marker",
		"its label on the next row", "Cost row", "reject all last in the same form on a request with options",
		"an ack button and reject all", "copy command button", "answered, actioned and withdrawn requests", "actioned by whom and when", "never stale",
		"filter box", "request id, story id, story title, class and question",
		"count badge and the waiting on you and everyone counts show the filtered numbers",
		"the tab's own count stays the unfiltered count of open requests waiting on you"} {
		if !strings.Contains(out, want) {
			t.Errorf("herdr --help lacks %q", want)
		}
	}
	if strings.Contains(out, "each option with its cost and a select") {
		t.Error("herdr --help still puts each option's cost and select on one row")
	}
	if strings.Contains(out, "two-line row") {
		t.Error("herdr --help still describes the old two-line Approvals row")
	}
	if strings.Contains(out, "panel is read-only") {
		t.Error("herdr --help still says the panel is read-only")
	}
	if strings.Contains(out, "--open --mine") {
		t.Error("herdr --help still says waiting on you reads --open --mine")
	}
	for _, bad := range []string{"subtitle", "class_title"} {
		if strings.Contains(out, bad) {
			t.Errorf("herdr --help still mentions %q in the Approvals header", bad)
		}
	}
	agents := strings.Join(strings.Fields(must(t, "help", "agents")), " ")
	for _, want := range []string{"The header shows the title Approvals, a count badge", "waiting on you (N)", "an active or all switch beside them"} {
		if !strings.Contains(agents, want) {
			t.Errorf("help agents lacks %q", want)
		}
	}
	if strings.Contains(agents, "subtitle of the class_title") {
		t.Error("help agents still describes a class_title subtitle in the Approvals header")
	}
}

func TestHerdrHelpDescribesTheRewordedMark(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"herdr", "--help"}, {"herdr", "install", "--help"}, {"help", "agents"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"marked reworded", "read it again before choosing", "an answer refused because the request was reworded"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
	}
}

func TestHerdrHelpNamesTheChoiceColours(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"herdr", "--help"}, {"help", "agents"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"reject all and its select in a muted red", "the recommended option's select in a muted green"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
		if strings.Contains(out, "then the recommendation") {
			t.Errorf("%v still describes a recommendation line below the options", args)
		}
	}
}

func TestHerdrInstallHelpNamesTheRequestsSwitch(t *testing.T) {
	isolate(t)
	out := strings.Join(strings.Fields(must(t, "herdr", "install", "--help")), " ")
	for _, want := range []string{"Approvals tab", "waiting on you (N)", "everyone (M)", "active or all switch beside them", "active by default",
		"settled lines only under all",
		"expands it to its card", "the option chosen with its label", "how (its proof)", "change button", "not yet actioned", "offers no change",
		"laid out like a story row", "status badge and the request id on the right", "the state the story was in",
		"filter box", "request id, story id, story title, class and question",
		"count badge and the waiting on you and everyone counts show the filtered numbers",
		"the tab's own count stays the unfiltered count of open requests waiting on you"} {
		if !strings.Contains(out, want) {
			t.Errorf("herdr install --help lacks %q", want)
		}
	}
}

func TestHerdrHelpDescribesNonJSONBodies(t *testing.T) {
	isolate(t)
	must(t, "init")
	for _, args := range [][]string{{"herdr", "--help"}, {"herdr", "install", "--help"}, {"help", "agents"}, {"help", "requests"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"id: label (cost: ...)", "decision card layout", "display-only option blocks", "plain muted text",
			"keeps ack and reject all", "a settled one shows neither", "a non-JSON body still takes only ack or reject"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
		for _, old := range []string{"not JSON renders as markdown", "shows as raw text with nothing a person can select"} {
			if strings.Contains(out, old) {
				t.Errorf("%v still says %q", args, old)
			}
		}
	}
}

func TestHerdrHelpDescribesAckRequests(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"herdr", "--help"}, {"help", "agents"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"an ack button and reject all", "--option ack", "copy command button", "Open in browser",
			"reject all last in the same form on a request with options", "naming the option that was refused"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q", args, want)
			}
		}
		for _, old := range []string{"shown read-only", "no select and no reject all"} {
			if strings.Contains(out, old) {
				t.Errorf("%v still says %q", args, old)
			}
		}
		if strings.Contains(out, "reject all always last") {
			t.Errorf("%v still says reject all is always last", args)
		}
	}
}
