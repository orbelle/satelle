package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/substratetest"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func pushFixture(t *testing.T) (dir, a, b string) {
	t.Helper()
	dir = isolate(t)
	must(t, "init")
	writeGatedWorkflow(t, dir)
	a = createID(t, "story", "create", "--title", "item a", "--workflow", "gated")
	b = createID(t, "story", "create", "--title", "item b", "--workflow", "gated")
	must(t, "story", "seat", a, "--session", "s-1")
	must(t, "story", "set", a, "--status", "st-two")
	return dir, a, b
}

func TestEditGateRefusesPushToAnotherItemsBranch(t *testing.T) {
	dir, _, b := pushFixture(t)
	for _, c := range []string{
		"git push origin HEAD:" + b,
		"git push origin HEAD:refs/heads/" + b,
		"git push origin --delete " + b,
		"git push -u origin " + b,
		"git status && git push origin HEAD:" + b,
	} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", c); !deny || !strings.Contains(why, b) {
			t.Errorf("%q: deny %v, reason %q; want a refusal naming %s", c, deny, why, b)
		}
	}
	for _, c := range []string{
		"A+=1 git push origin HEAD:" + b,
		`A="1" "git" push origin HEAD:` + b,
		"A=1; git push origin HEAD:" + b,
	} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", c); !deny || !(strings.Contains(why, b) || strings.Contains(why, "fail-closed rule")) {
			t.Errorf("%q: deny %v, reason %q; want a refusal naming %s or the fail-closed rule", c, deny, why, b)
		}
	}
}

func TestEditGateRefusesPushWithoutAnEditingSeat(t *testing.T) {
	dir, _, b := pushFixture(t)
	must(t, "story", "seat", b, "--session", "s-1")
	if deny, why := hookGate(t, dir, "s-1", "Bash", "", "git push origin HEAD:"+b); !deny || !strings.Contains(why, b) {
		t.Errorf("a seat on %s in a state with no tree performer let its branch be pushed: %q", b, why)
	}
	if deny, why := hookGate(t, dir, "", "Bash", "", "git push origin HEAD:"+b); !deny || !strings.Contains(why, "no session id") {
		t.Errorf("a push with no session: deny %v, %q", deny, why)
	}
	if err := os.WriteFile(filepath.Join(dir, ".satelle", "workflows", "gated.toml"), []byte("not = [valid"), 0o644); err != nil {
		t.Fatal(err)
	}
	if deny, _ := hookGate(t, dir, "s-1", "Bash", "", "git push origin HEAD:"+b); !deny {
		t.Error("with an invalid configuration a push to another item's branch was allowed")
	}
}

func TestEditGateAllowsPushToOwnItemsBranch(t *testing.T) {
	dir, a, _ := pushFixture(t)
	for _, c := range []string{
		"git push -u origin " + a,
		"git push -u origin HEAD:refs/heads/" + a,
		"git push origin HEAD:" + a,
		"git push origin --delete " + a,
		"git status && git push origin HEAD:refs/heads/" + a,
		"git -C " + dir + " push origin HEAD:refs/heads/" + a,
		"git --no-pager push origin HEAD:" + a,
		`"git" push origin HEAD:` + a,
	} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", c); deny {
			t.Errorf("%q: refused: %s", c, why)
		}
	}
	if deny, why := hookGate(t, dir, "s-1", "Bash", "", "cd "+dir+" && git push origin HEAD:"+a); !deny || !strings.Contains(why, "cd rule") {
		t.Errorf("a push after cd: deny %v (%s), want refused under the cd rule", deny, why)
	}
	for _, c := range []string{"go test ./...", "ls", "go test ./... 2>&1 | tail -5", "time go test ./..."} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", c); deny {
			t.Errorf("%q: refused: %s", c, why)
		}
	}
}

func withBranchPrefixes(t *testing.T, dir, list string) {
	t.Helper()
	p := filepath.Join(dir, ".satelle", "satelle.toml")
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(body, []byte("\n[repo]\nbranch_prefixes = "+list+"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEditGateRefusesPushToAnotherItemsPrefixedBranch(t *testing.T) {
	dir, _, b := pushFixture(t)
	if deny, why := hookGate(t, dir, "s-1", "Bash", "", "git push origin HEAD:feature/"+b); deny {
		t.Errorf("with no branch_prefixes, feature/%s is not an item branch: refused: %s", b, why)
	}
	withBranchPrefixes(t, dir, `["feature/"]`)
	for _, c := range []string{
		"git push origin HEAD:feature/" + b,
		"git push origin HEAD:refs/heads/feature/" + b,
		"git push origin --delete feature/" + b,
	} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", c); !deny || !strings.Contains(why, "item "+b) {
			t.Errorf("%q: deny %v, reason %q; want a refusal naming %s", c, deny, why, b)
		}
	}
	if deny, why := hookGate(t, dir, "s-1", "Bash", "", "git push origin HEAD:"+b); !deny || !strings.Contains(why, b) {
		t.Errorf("the bare branch %s: deny %v, %q", b, deny, why)
	}
	if deny, why := hookGate(t, dir, "s-1", "Bash", "", "git push origin HEAD:feature/topic"); deny {
		t.Errorf("feature/topic names no item: refused: %s", why)
	}
}

func TestEditGateAllowsPushToOwnItemsPrefixedBranch(t *testing.T) {
	dir, a, _ := pushFixture(t)
	withBranchPrefixes(t, dir, `["feature/"]`)
	for _, c := range []string{
		"git push -u origin HEAD:feature/" + a,
		"git push origin HEAD:refs/heads/feature/" + a,
		"git push origin HEAD:" + a,
	} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", c); deny {
			t.Errorf("%q: refused: %s", c, why)
		}
	}
}

func TestPushVerdictPrefixesNeverUnguardAnItem(t *testing.T) {
	queue := item.Item{ID: "que_build", Title: "build queue"}
	lookup := func(id string) (item.Item, bool, error) {
		if id == queue.ID {
			return queue, true, nil
		}
		return item.Item{}, false, nil
	}
	seats := func() ([]item.Seat, error) { return nil, nil }
	scope := func(item.Item) (string, error) { return workflow.EditsTree, nil }
	for _, row := range []struct {
		branch   string
		prefixes []string
		allowed  bool
	}{
		{"que_build", nil, false},
		{"que_build", []string{"que", "que_", "q"}, false},
		{"que_build", []string{"feature/"}, false},
		{"feature/que_build", []string{"feature/"}, false},
		{"feature/que_build", []string{"feature"}, true},
		{"topic/x", nil, true},
		{"topic/x", []string{"que", "que_", "q"}, true},
		{"topic/x", []string{"feature/", "topic/"}, true},
	} {
		v := pushVerdict("s-1", row.branch, row.prefixes, lookup, seats, scope)
		if v.Allow != row.allowed {
			t.Errorf("%q with %q: allowed %v (%s), want %v", row.branch, row.prefixes, v.Allow, v.Reason, row.allowed)
		}
		if !v.Allow && !strings.Contains(v.Reason, "item que_build") {
			t.Errorf("%q with %q: reason %q, want it to name que_build", row.branch, row.prefixes, v.Reason)
		}
	}
	broken := func(id string) (item.Item, bool, error) {
		if id == "sto_1" {
			return item.Item{}, false, errors.New("unreadable")
		}
		return item.Item{}, false, nil
	}
	if v := pushVerdict("s-1", "feature/sto_1", []string{"feature/"}, broken, seats, scope); v.Allow || !strings.Contains(v.Reason, "cannot be read") {
		t.Errorf("an unreadable lookup of the stripped id: %+v, want refused", v)
	}
}

func substrateSkillBody(t *testing.T, rel string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(substratetest.Root(t), "skills", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func skillLine(t *testing.T, rel, line string) string {
	t.Helper()
	if !strings.Contains(substrateSkillBody(t, rel), line) {
		t.Fatalf("%s no longer holds %q", rel, line)
	}
	return line
}

func TestSkillPushFormsAreRead(t *testing.T) {
	substrate := skillLine(t, "substrate.md", "git push -u origin <id>")
	prReady := skillLine(t, "satelle-pr-ready-check/SKILL.md", "git push -u origin <branch>")
	release := skillLine(t, "release/SKILL.md", "git push origin HEAD:refs/heads/main")
	toMain := "git push origin <id>:main"
	substrateToMain := strings.Contains(substrateSkillBody(t, "substrate.md"), toMain)

	dir, a, b := pushFixture(t)
	for _, line := range []string{strings.ReplaceAll(substrate, "<id>", "X"), strings.ReplaceAll(prReady, "<branch>", "X")} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", strings.ReplaceAll(line, "X", a)); deny {
			t.Errorf("%q for the session's own item: refused: %s", line, why)
		}
		if deny, _ := hookGate(t, dir, "s-1", "Bash", "", strings.ReplaceAll(line, "X", b)); !deny {
			t.Errorf("%q for another item: allowed", line)
		}
	}

	if substrateToMain {
		d := createID(t, "story", "create", "--title", "substrate item", "--workflow", "gated")
		must(t, "story", "seat", d, "--session", "s-d")
		doneItem(t, dir, d)
		if deny, why := hookGate(t, dir, "s-d", "Bash", "", strings.ReplaceAll(toMain, "<id>", d)); deny {
			t.Errorf("a done substrate item's push to main: refused: %s", why)
		}
	}
	r := createID(t, "story", "create", "--title", "release run", "--workflow", "gated")
	must(t, "story", "seat", r, "--session", "s-r")
	if deny, why := hookGate(t, dir, "s-r", "Bash", "", release); deny {
		t.Errorf("the release push to main: refused: %s", why)
	}
}

func doneItem(t *testing.T, dir, id string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "story", "set", id, "--status", "st-two")
	must(t, "story", "set", id, "--status", "st-three")
}

func TestEditGateAllowsReleaseAndSubstratePushesToMain(t *testing.T) {
	dir, _, _ := pushFixture(t)
	r := createID(t, "story", "create", "--title", "release run", "--workflow", "gated")
	must(t, "story", "seat", r, "--session", "s-r")
	for _, c := range []string{
		"git push origin HEAD:refs/heads/main",
		"git push -q origin --delete release/" + r,
		"git push -q origin HEAD:refs/heads/release/x",
	} {
		if deny, why := hookGate(t, dir, "s-r", "Bash", "", c); deny {
			t.Errorf("%q: refused: %s", c, why)
		}
	}
	d := createID(t, "story", "create", "--title", "substrate item", "--workflow", "gated")
	must(t, "story", "seat", d, "--session", "s-d")
	doneItem(t, dir, d)
	if deny, why := hookGate(t, dir, "s-d", "Bash", "", "git push origin "+d+":main"); deny {
		t.Errorf("a done substrate item's push to main: refused: %s", why)
	}
	if deny, why := hookGate(t, dir, "s-r", "Bash", "", "git push origin main:"+d); !deny || !strings.Contains(why, d) {
		t.Errorf("a push to item %s's branch from the release session: deny %v, %q", d, deny, why)
	}
}

func TestEditGateRefusesUnreadPushLines(t *testing.T) {
	dir, a, _ := pushFixture(t)
	for _, c := range []string{`cd "$D" && git push origin HEAD:refs/heads/` + a, "time git push origin HEAD:" + a} {
		if deny, why := hookGate(t, dir, "s-1", "Bash", "", c); !deny || !strings.Contains(why, "fail-closed rule") {
			t.Errorf("%q: deny %v, %q; want the fail-closed refusal", c, deny, why)
		}
	}
	if deny, why := hookGate(t, dir, "s-1", "Bash", "", "git -C "+dir+" push origin HEAD:refs/heads/"+a); deny {
		t.Errorf("the named plain rewrite was refused: %s", why)
	}
}
