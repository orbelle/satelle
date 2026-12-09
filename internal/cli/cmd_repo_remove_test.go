package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func repoRemoveRegistered(t *testing.T) (string, string) {
	t.Helper()
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "git@github.com:o/r.git")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	return dir, co
}

func trackedHas(t *testing.T, dir, name string) bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ".satelle", "repos.toml"))
	if err != nil {
		return false
	}
	return strings.Contains(string(b), "[repos."+name+"]")
}

func TestRepoRemoveUnregistersAndUnmaps(t *testing.T) {
	dir, co := repoRemoveRegistered(t)
	part := filepath.Join(dir, ".satelle", "repos", "r")
	if err := os.MkdirAll(part, 0o755); err != nil {
		t.Fatal(err)
	}
	out := must(t, "repo", "remove", "r", "--session", "s-1")
	if trackedHas(t, dir, "r") {
		t.Errorf("repos.toml still declares r")
	}
	if _, ok := mapAt(t, dir)["r"]; ok {
		t.Errorf("the map still holds r: %v", mapAt(t, dir))
	}
	if _, err := os.Stat(filepath.Join(co, ".git")); err != nil {
		t.Errorf("the checkout was touched: %v", err)
	}
	if _, err := os.Stat(part); err != nil {
		t.Errorf("the part directory was removed: %v", err)
	}
	for _, want := range []string{"removed r from .satelle/repos.toml", "from .satelle/repos.local.toml", "left the checkout " + co + " on disk", ".satelle/repos/r/ is left", "commit .satelle/repos.toml"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, ok := repoList(t)["r"]; ok {
		t.Error("repo list still shows r")
	}
}

func TestRepoRemoveInLinkedWorktreeUnmapsSharedMap(t *testing.T) {
	noTempRoots(t)
	f := newSharedMapFixture(t, false)
	co := checkoutWith(t, "git@github.com:o/r.git")
	must(t, "-C", f.wt1, "repo", "add", "r", "--path", co, "--session", "s-9")
	out := must(t, "-C", f.wt1, "repo", "remove", "r", "--session", "s-9")
	shared := filepath.Join(f.ctl, ".satelle", "repos.local.toml")
	if trackedHas(t, f.wt1, "r") {
		t.Error("wt1's repos.toml still declares r")
	}
	if !trackedHas(t, f.ctl, "r") {
		t.Error("the main checkout's committed repos.toml lost r")
	}
	if _, ok := mapAt(t, f.ctl)["r"]; ok {
		t.Errorf("the shared map still holds r: %v", mapAt(t, f.ctl))
	}
	if _, err := os.Lstat(filepath.Join(f.wt1, ".satelle", "repos.local.toml")); !os.IsNotExist(err) {
		t.Errorf("the worktree wrote its own repos.local.toml: %v", err)
	}
	if !strings.Contains(out, "from "+shared) || !strings.Contains(out, "shared by every worktree") {
		t.Errorf("remove output:\n%s", out)
	}
	if _, err := os.Stat(co); err != nil {
		t.Errorf("the checkout was touched: %v", err)
	}
	rel, err := filepath.Rel(f.wt1, shared)
	if err != nil {
		t.Fatal(err)
	}
	if deny, reason := hookGate(t, f.wt1, "s-9", "Edit", rel, ""); !deny {
		t.Errorf("a hand edit of the shared map from the seated worktree was allowed: %q", reason)
	}
}

func TestRepoRemoveRefusesWhileAnOpenItemTargetsIt(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	id := createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", "r")
	before := snapMaps(t, dir)
	_, err := run(t, "", "repo", "remove", "r", "--session", "s-1")
	if err == nil || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "open items") {
		t.Errorf("remove with an open item: %v", err)
	}
	sameSnap(t, "open item", before, snapMaps(t, dir))
	for _, st := range []string{"st-plan", "st-build", "st-done"} {
		must(t, "story", "set", id, "--status", st)
	}
	must(t, "repo", "remove", "r", "--session", "s-1")
	if trackedHas(t, dir, "r") {
		t.Error("repos.toml still declares r after the item closed")
	}
}

func TestRepoRemoveRefusals(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"self", []string{"self", "--session", "s-1"}, "self is the control repository"},
		{"unknown", []string{"nope", "--session", "s-1"}, "neither registered"},
		{"no session", []string{"r"}, "no session id"},
	} {
		before := snapMaps(t, dir)
		_, err := run(t, "", append([]string{"repo", "remove"}, c.args...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if c.name == "unknown" && !strings.Contains(err.Error(), "satelle repo list") {
			t.Errorf("unknown: %v names no way to list the registered repositories", err)
		}
		sameSnap(t, c.name, before, snapMaps(t, dir))
	}

	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	orig := readFileString(t, settings)
	writeFile(t, settings, strings.Replace(orig, `locked_paths = ["locked/**"]`, `locked_paths = ["locked/**", ".satelle/repos.local.toml"]`, 1))
	before := snapMaps(t, dir)
	if _, err := run(t, "", "repo", "remove", "r", "--session", "s-1"); err == nil || !strings.Contains(err.Error(), "locked path") {
		t.Errorf("locked repos.local.toml: %v", err)
	}
	sameSnap(t, "locked", before, snapMaps(t, dir))
	writeFile(t, settings, orig)

	local := filepath.Join(dir, ".satelle", "repos.local.toml")
	inside := filepath.Join(dir, ".satelle", "inside.toml")
	if err := os.Rename(local, inside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, local); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	before = snapMaps(t, dir)
	if _, err := run(t, "", "repo", "remove", "r", "--session", "s-1"); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("symlinked repos.local.toml: %v", err)
	}
	sameSnap(t, "symlink", before, snapMaps(t, dir))
}

func TestRepoRemoveMappingOnlyName(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	n2, keep := checkoutWith(t, ""), checkoutWith(t, "")
	writeFile(t, filepath.Join(dir, ".satelle", "repos.local.toml"), "[repos.n2]\npath = \""+n2+"\"\n[repos.keep]\npath = \""+keep+"\"\n")
	tracked := filepath.Join(dir, ".satelle", "repos.toml")
	before := snapEntry(t, tracked)
	out := must(t, "repo", "remove", "n2", "--session", "s-1")
	if m := mapAt(t, dir); len(m) != 1 || m["keep"] != keep {
		t.Errorf("map after remove: %v", m)
	}
	if after := snapEntry(t, tracked); after != before {
		t.Errorf("repos.toml changed: %q -> %q", before, after)
	}
	if !strings.Contains(out, "removed the mapping of n2") || strings.Contains(out, ".satelle/repos.toml") {
		t.Errorf("remove output:\n%s", out)
	}
	if _, err := os.Stat(n2); err != nil {
		t.Errorf("the checkout was touched: %v", err)
	}
}

func TestRepoRemovedElsewhereLeavesMappingNamedFix(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	writeFile(t, filepath.Join(dir, ".satelle", "repos.toml"), "")
	repos, rep, _, _ := doctorRepos(t)
	for _, is := range repos {
		if strings.Contains(is.Problem, "repos.r") {
			t.Errorf("doctor reports the left-over mapping as an issue: %+v", is)
		}
	}
	noted := func(notes []string) bool {
		for _, n := range notes {
			if strings.Contains(n, "repos.r") && strings.Contains(n, "satelle repo remove r --session") {
				return true
			}
		}
		return false
	}
	if !noted(rep.Notes) {
		t.Errorf("doctor does not name satelle repo remove for the left-over mapping: %v", rep.Notes)
	}
	if warns := validateRepoWarnings(t, dir); !noted(warns) {
		t.Errorf("validate does not name satelle repo remove: %v", warns)
	}
	out := must(t, "repo", "remove", "r", "--session", "s-1")
	if strings.Contains(out, ".satelle/repos.toml") {
		t.Errorf("remove of a mapping-only name touched repos.toml:\n%s", out)
	}
	if _, rep, _, _ := doctorRepos(t); noted(rep.Notes) {
		t.Errorf("doctor still notes r after remove: %v", rep.Notes)
	}
}

func TestRepoRemoveHelp(t *testing.T) {
	repoControl(t, "", "s-1")
	out := must(t, "repo", "remove", "--help")
	for _, want := range []string{"repos.toml", "repos.local.toml", "on disk", ".satelle/repos/<name>/", "does not resolve in the working tree", "the seat's base commit", "read-only object reads", "refused by name",
		"terminal mark", "last committed version", "git rev-list", "Beyond that history query and those object reads"} {
		if !strings.Contains(out, want) {
			t.Errorf("repo remove --help lacks %q:\n%s", want, out)
		}
	}
	if out := must(t, "repo", "--help"); !strings.Contains(out, "remove") {
		t.Errorf("repo --help lacks remove:\n%s", out)
	}
	out = must(t, "help", "configuration", "--session", "s-1")
	for _, want := range []string{"satelle repo remove", "base commit", "terminal mark", "last committed version"} {
		if !strings.Contains(out, want) {
			t.Errorf("help configuration lacks %q in how satelle repo remove judges an item", want)
		}
	}
}

const partDelivery = `name = "delivery"
[states.intake]
start = true
[states.cancelled]
terminal = true
[[transition]]
from = ["intake"]
to = "cancelled"
`

func writePart(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, ".satelle", "repos", "r", "workflows", "delivery.toml"), partDelivery)
}

func commitTree(t *testing.T, dir, msg string) {
	t.Helper()
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

func cancelledOnPart(t *testing.T) []string {
	t.Helper()
	var ids []string
	for range 3 {
		id := createID(t, "story", "create", "--title", "t", "--workflow", "r/delivery", "--repo", "r")
		moveUnmarked(t, id, "intake", "cancelled")
		ids = append(ids, id)
	}
	return ids
}

func moveUnmarked(t *testing.T, id, from, to string) {
	t.Helper()
	k := openTestKernel(t)
	if _, err := k.Ledger.Append(id, item.KindTransitioned, "test", item.Move{From: from, To: to}); err != nil {
		t.Fatal(err)
	}
	if err := k.Cache.SyncItem(k.Ledger, id); err != nil {
		t.Fatal(err)
	}
}

func seatAfterPart(t *testing.T, session string) {
	t.Helper()
	id := createID(t, "story", "create", "--title", "remove r", "--workflow", "planned")
	must(t, "story", "set", id, "--status", "st-plan")
	must(t, "story", "set", id, "--status", "st-build")
	must(t, "story", "seat", id, "--session", session)
}

func basePartFixture(t *testing.T) string {
	t.Helper()
	dir, _ := repoRemoveRegistered(t)
	writePart(t, dir)
	must(t, "validate")
	commitTree(t, dir, "onboard r")
	cancelledOnPart(t)
	seatAfterPart(t, "s-2")
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commitTree(t, dir, "remove the part of r")
	return dir
}

func removedCleanly(t *testing.T, dir string) {
	t.Helper()
	if trackedHas(t, dir, "r") {
		t.Error("repos.toml still declares r")
	}
	if _, ok := mapAt(t, dir)["r"]; ok {
		t.Errorf("the map still holds r: %v", mapAt(t, dir))
	}
}

func TestRepoRemoveJudgesItemsByTheBaseWorkflowWhenThePartIsDeleted(t *testing.T) {
	dir := basePartFixture(t)
	must(t, "repo", "remove", "r", "--session", "s-2")
	removedCleanly(t, dir)
	status := strings.TrimSpace(gittest.Git(t, dir, "status", "--porcelain"))
	if status != "M .satelle/repos.toml" {
		t.Errorf("remove changed more than repos.toml in the tree:\n%s", status)
	}
}

func TestRepoRemoveJudgesItemsByTheBaseWorkflowWhenThePartIsRestoredUncommitted(t *testing.T) {
	dir := basePartFixture(t)
	writePart(t, dir)
	writeFile(t, filepath.Join(dir, ".satelle", "repos", "r", "constitution.md"), "# r\n")
	c, err := kernel.LoadConfig(filepath.Join(dir, ".satelle"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Unresolved()["r"]) == 0 {
		t.Fatal("the restored part is not refused as unresolved, so the fixture does not reproduce the case")
	}
	must(t, "repo", "remove", "r", "--session", "s-2")
	removedCleanly(t, dir)
}

func TestRepoRemoveRefusesAnItemItCannotJudge(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	seatAfterPart(t, "s-2")
	writePart(t, dir)
	ids := cancelledOnPart(t)
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commitTree(t, dir, "remove the part of r")
	before := snapMaps(t, dir)
	_, err := run(t, "", "repo", "remove", "r", "--session", "s-2")
	if err == nil {
		t.Fatal("remove judged items whose workflow resolves from no source")
	}
	for _, want := range append(ids, "cannot judge", "does not resolve in the working tree", "no terminal mark", "base commit", "history from HEAD") {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "open items") {
		t.Errorf("refusal calls an unjudged item open: %v", err)
	}
	sameSnap(t, "unjudged", before, snapMaps(t, dir))
}

func TestRepoRemoveRefusesWhenTheConfigurationDoesNotLoad(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", "r")
	writeFile(t, filepath.Join(dir, ".satelle", "workflows", "broken.toml"), "name = [\n")
	before := snapMaps(t, dir)
	_, err := run(t, "", "repo", "remove", "r", "--session", "s-1")
	if err == nil || !strings.Contains(err.Error(), "does not load") || !strings.Contains(err.Error(), "broken.toml") {
		t.Errorf("remove with a configuration that does not load: %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "open items") {
		t.Errorf("a load error was read as open items: %v", err)
	}
	sameSnap(t, "broken configuration", before, snapMaps(t, dir))
}

func TestRepoRemoveCountsAnItemAPersonClosedAsClosed(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	seatAfterPart(t, "s-2")
	writePart(t, dir)
	commitTree(t, dir, "onboard r")
	var ids []string
	for range 2 {
		ids = append(ids, createID(t, "story", "create", "--title", "t", "--workflow", "r/delivery", "--repo", "r"))
	}
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commitTree(t, dir, "remove the part of r")
	if _, err := run(t, "", "repo", "remove", "r", "--session", "s-2"); err == nil || !strings.Contains(err.Error(), "is the target of open items") {
		t.Fatalf("remove before the close: %v", err)
	}
	for _, id := range ids {
		must(t, "story", "set", id, "--status", "cancelled", "--reason", "moved")
	}
	must(t, "repo", "remove", "r", "--session", "s-2")
	removedCleanly(t, dir)
}

func TestRepoRemoveCountsAnItemByItsTerminalMark(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	seatAfterPart(t, "s-2")
	writePart(t, dir)
	for range 3 {
		id := createID(t, "story", "create", "--title", "t", "--workflow", "r/delivery", "--repo", "r")
		must(t, "story", "set", id, "--status", "cancelled")
	}
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commitTree(t, dir, "remove the part of r")
	must(t, "repo", "remove", "r", "--session", "s-2")
	removedCleanly(t, dir)
}

func historyPartFixture(t *testing.T, open bool) (string, []string, string) {
	t.Helper()
	dir, _ := repoRemoveRegistered(t)
	seatAfterPart(t, "s-2")
	writePart(t, dir)
	must(t, "validate")
	commitTree(t, dir, "onboard r")
	ids := cancelledOnPart(t)
	var openID string
	if open {
		openID = createID(t, "story", "create", "--title", "t", "--workflow", "r/delivery", "--repo", "r")
	}
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commitTree(t, dir, "remove the part of r")
	return dir, ids, openID
}

func TestRepoRemoveJudgesItemsByTheLastCommittedWorkflow(t *testing.T) {
	dir, _, _ := historyPartFixture(t, false)
	must(t, "repo", "remove", "r", "--session", "s-2")
	removedCleanly(t, dir)
	status := strings.TrimSpace(gittest.Git(t, dir, "status", "--porcelain"))
	if status != "M .satelle/repos.toml" {
		t.Errorf("remove changed more than repos.toml in the tree:\n%s", status)
	}
}

func TestRepoRemoveJudgesByHistoryWithNoSeatBase(t *testing.T) {
	dir, _, _ := historyPartFixture(t, false)
	id := createID(t, "story", "create", "--title", "remove r again", "--workflow", "planned")
	must(t, "story", "set", id, "--status", "st-plan")
	must(t, "story", "set", id, "--status", "st-build")
	plantSeatAt(t, id, "s-3", dir)
	must(t, "repo", "remove", "r", "--session", "s-3")
	removedCleanly(t, dir)
}

func TestRepoRemoveNamesAnItemOpenByTheLastCommittedWorkflow(t *testing.T) {
	dir, ids, openID := historyPartFixture(t, true)
	before := snapMaps(t, dir)
	_, err := run(t, "", "repo", "remove", "r", "--session", "s-2")
	if err == nil || !strings.Contains(err.Error(), "is the target of open items") || !strings.Contains(err.Error(), openID) {
		t.Fatalf("remove with an item open by the last committed workflow: %v", err)
	}
	if strings.Contains(err.Error(), "cannot judge") {
		t.Errorf("an item the history judges was called cannot judge: %v", err)
	}
	for _, id := range ids {
		if strings.Contains(err.Error(), id) {
			t.Errorf("a cancelled item %s was named: %v", id, err)
		}
	}
	sameSnap(t, "open by history", before, snapMaps(t, dir))
}

func TestRepoRemoveNamesAnItemOpenByTheBaseWorkflow(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	writePart(t, dir)
	must(t, "validate")
	commitTree(t, dir, "onboard r")
	cancelledOnPart(t)
	id := createID(t, "story", "create", "--title", "t", "--workflow", "r/delivery", "--repo", "r")
	moveUnmarked(t, id, "cancelled", "intake")
	seatAfterPart(t, "s-2")
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commitTree(t, dir, "remove the part of r")
	_, err := run(t, "", "repo", "remove", "r", "--session", "s-2")
	if err == nil || !strings.Contains(err.Error(), "is the target of open items "+id) || strings.Contains(err.Error(), "cannot judge") {
		t.Errorf("remove with an item open by the base workflow: %v", err)
	}
}
