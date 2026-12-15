package help

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledgerstore"
)

func TestTopicsShipWithTitles(t *testing.T) {
	want := map[string]bool{"satelle": false, "workflows": false, "edit-gate": false, "configuration": false, "ledger-store": false, "agents": false}
	for _, top := range List() {
		if top.Title == "" || top.Body == "" {
			t.Errorf("topic %q has no title or body", top.Name)
		}
		if _, ok := want[top.Name]; ok {
			want[top.Name] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("topic %q is missing", name)
		}
	}
}

func TestProjectAndWorkspaceDefinedOnce(t *testing.T) {
	top, ok := Get("projects")
	if !ok {
		t.Fatal("no projects topic")
	}
	for _, want := range []string{"A **project** is a repo or directory", "bound to at most one satelle.dev project", "A **workspace** is a collection of projects on satelle.dev"} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the projects topic lacks %q", want)
		}
	}
	for _, other := range List() {
		if other.Name == "projects" {
			continue
		}
		if strings.Contains(other.Body, "is a repo or directory") || strings.Contains(other.Body, "is a collection of projects") {
			t.Errorf("topic %s defines a word again", other.Name)
		}
	}
	if s, _ := Get("satelle"); !strings.Contains(s.Body, "satelle help projects") {
		t.Error("the satelle topic does not point to satelle help projects")
	}
}

func TestWorkspaceSetupDocumented(t *testing.T) {
	conf, ok := Get("configuration")
	if !ok {
		t.Fatal("no configuration topic")
	}
	for _, want := range []string{"satelle setup check --help", "satelle validate"} {
		if !strings.Contains(conf.Body, want) {
			t.Errorf("the configuration topic's setup checklist section lacks %q", want)
		}
	}
}

func TestQueueFilesDocumented(t *testing.T) {
	for topic, wants := range map[string][]string{
		"queues":    {".satelle/queues/<name>.toml", `enqueue = ["release"]`, "satelle queue set` refuses"},
		"workflows": {`enqueue = ["<name>"]`, ".satelle/queues/<name>.toml"},
	} {
		top, ok := Get(topic)
		if !ok {
			t.Fatalf("no %s topic", topic)
		}
		for _, want := range wants {
			if !strings.Contains(top.Body, want) {
				t.Errorf("the %s topic lacks %q", topic, want)
			}
		}
	}
}

func TestTriggerExitConventionDocumented(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	for _, want := range []string{"exit 0 runs the gate, exit 1 skips it", "trigger <skill> failed (exit <code>); the gate ran"} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the workflows topic lacks %q", want)
		}
	}
}

func TestLedgerStoreContractDocumented(t *testing.T) {
	top, ok := Get("ledger-store")
	if !ok {
		t.Fatal("no ledger-store topic")
	}
	for _, want := range []string{
		"satelle runs the command once per operation, with the configured args, then the operation and its operands; credentials come from the command's own environment (for Azure, the managed identity), never from satelle.",
		"- `put-if-absent <key>`: reads the object body on stdin. Exit 0 = created. Exit 3 = an object with that key already exists, and it prints that object's body to stdout so satelle can compare. Anything else is an error.",
		"- `get <key>`: writes the body to stdout. Exit 0 = found. Exit 4 = no such key.",
		"- `list <prefix> [<after-key>]`: prints the keys under the prefix, one per line, sorted, starting after `<after-key>` when given. Exit 0, including when there are none.",
		"`error: <code>: <message>`, where `<code>` is one of `auth`, `not-found`, `conflict`, `unavailable`, `invalid`.",
		"- Keys are ASCII `[A-Za-z0-9._/-]`, at most 512 bytes; bodies are at most 64 MiB.",
		"exit 2 with\n  code `invalid`",
		"`LC_ALL=C sort`",
		"`conformance/<run>/`",
		"`SATELLE_TOKEN` and `SATELLE_NODE_TOKEN`",
		"adapters/satelle-store-fs",
		ledgerstore.CheckListEmpty, ledgerstore.CheckGetMissing, ledgerstore.CheckPutNew, ledgerstore.CheckPutExisting,
		ledgerstore.CheckGetPresent, ledgerstore.CheckListSorted, ledgerstore.CheckListAfter, ledgerstore.CheckErrorLine,
	} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the ledger-store topic lacks %q", want)
		}
	}
	if c, _ := Get("configuration"); !strings.Contains(c.Body, "[ledger]") || !strings.Contains(c.Body, "satelle help ledger-store") {
		t.Error("the configuration topic does not document [ledger]")
	}
}

func TestLedgerStoreChoiceDocumented(t *testing.T) {
	top, _ := Get("ledger-store")
	for _, want := range []string{
		"## Choosing the store", `store = "satelle.dev"`, `store = "local"`,
		"is `satelle.dev` while signed in", "`local` otherwise",
		"## Push, pull and status", "satelle ledger status", "performer-output-<event id>",
		"No hook, gate, story or ledger read",
		"`satelle remote fire`, a remote placement", "store-test checks only a configured store\ncommand",
		"and `args` may be omitted",
	} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the ledger-store topic lacks %q", want)
		}
	}
	if strings.Contains(top.Body, "satelle sync") {
		t.Error("the ledger-store topic names the removed satelle sync")
	}
}

func TestNoFallbackMemberIsAnErrorDocumented(t *testing.T) {
	bodies := map[string]string{}
	for _, top := range List() {
		if top.Name == "workflows" || top.Name == "agents" {
			bodies[top.Name] = strings.Join(strings.Fields(top.Body), " ")
		}
	}
	wants := map[string][]string{
		"workflows": {"could not be asked and has no fallback", "makes the gate an error, whatever its `combine`"},
		"agents":    {"no fallback that could not be asked makes the gate an error", "whatever its `combine`"},
	}
	for name, ws := range wants {
		for _, want := range ws {
			if !strings.Contains(bodies[name], want) {
				t.Errorf("%s topic lacks %q", name, want)
			}
		}
	}
	if strings.Contains(bodies["workflows"], "carry never carries over it. A panel that does not pass is a reject") {
		t.Errorf("workflows topic still states the old panel rule")
	}
}

func TestAgentsTopicDocumentsAgy(t *testing.T) {
	var agents string
	for _, top := range List() {
		if top.Name == "agents" {
			agents = top.Body
		}
	}
	for _, want := range []string{"agy", "--input-format stream-json", "--settings", "--add-dir", "PreToolUse", "command(*)", ".agents/hooks.json", ".antigravity/settings.json", "AGY_CLI_DISABLE_AUTO_UPDATE"} {
		if !strings.Contains(agents, want) {
			t.Errorf("agents topic lacks %q", want)
		}
	}
}

func TestAgentsTopicDocumentsPiGuard(t *testing.T) {
	var agents string
	for _, top := range List() {
		if top.Name == "agents" {
			agents = top.Body
		}
	}
	for _, want := range []string{"## pi", "--extension", "hidden hook deny verb", "tool_call", "fails closed", `CMD="satelle story"; $CMD set`} {
		if !strings.Contains(agents, want) {
			t.Errorf("agents topic lacks %q", want)
		}
	}
	if strings.Contains(agents, "pi | --tools | plain denies removed from the grant; a scoped deny on a shell grant is refused") {
		t.Error("agents topic still says pi refuses every scoped deny on a shell grant")
	}
}

func TestReadBoundFoldersDocumented(t *testing.T) {
	for topic, wants := range map[string][]string{
		"workflows":     {"`[dispatch] read_bound`", "is also visible, read-only", "an entry that is or holds a home folder fails configuration loading", "or a folder to keep visible is or holds one of them"},
		"configuration": {"read_bound = []", "a judge sees read-only inside the read bound", "an entry that is or holds a home folder fails loading"},
	} {
		top, ok := Get(topic)
		if !ok {
			t.Fatalf("no %s topic", topic)
		}
		flat := strings.Join(strings.Fields(top.Body), " ")
		for _, want := range wants {
			if !strings.Contains(flat, want) {
				t.Errorf("%s topic lacks %q", topic, want)
			}
		}
	}
}

func TestAgentsTopicDocumentsTargetItems(t *testing.T) {
	var agents string
	for _, top := range List() {
		if top.Name == "agents" {
			agents = top.Body
		}
	}
	flat := strings.Join(strings.Fields(agents), " ")
	for _, want := range []string{"## Target items", "--setting-sources user --restricted", "satelle confines grok by its `--tools` list, its `--deny` rules and the target scratch and environment confinement, with no grok sandbox profile", "satelle passes grok no `--sandbox` flag", "satelle passes no harness its own sandbox profile; on Linux satelle wraps every read-only judge in its own mount namespace (the read bound)", "`GROK_SANDBOX` and `__GROK_INSIDE_BWRAP` are removed", "allowUnsandboxedCommands: false", "scratch folder", "protected-tier", "harness-confinement.md"} {
		if !strings.Contains(flat, want) {
			t.Errorf("agents topic lacks %q", want)
		}
	}
	for _, gone := range []string{"grok under its `--sandbox`", "--sandbox read-only", "foreign sandbox", "uid_map", "as it passes claude, agy and cursor-agent no sandbox profile of their own"} {
		if strings.Contains(flat, gone) {
			t.Errorf("agents topic still says %q", gone)
		}
	}
}

func TestAgentsTopicDocumentsCursor(t *testing.T) {
	var agents, workflows string
	for _, top := range List() {
		switch top.Name {
		case "agents":
			agents = top.Body
		case "workflows":
			workflows = top.Body
		}
	}
	for _, want := range []string{"cursor-agent", "--mode ask", "--force", "CURSOR_CONFIG_DIR", "Shell(**)", "heredoc"} {
		if !strings.Contains(agents, want) {
			t.Errorf("agents topic lacks %q", want)
		}
	}
	if strings.Contains(agents, "Shell(**satelle**)") {
		t.Error("agents topic still names the per-command Shell(**satelle**) rule")
	}
	if !strings.Contains(workflows, "satelle help agents") {
		t.Error("workflows does not point to satelle help agents")
	}
}

func TestEditGateTopicDocumentsCursorIDE(t *testing.T) {
	gate, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	agents, ok := Get("agents")
	if !ok {
		t.Fatal("no agents topic")
	}
	body := strings.Join(strings.Fields(gate.Body), " ")
	if !strings.Contains(gate.Body, "\n## Cursor IDE sessions\n") {
		t.Error("edit-gate lacks the ## Cursor IDE sessions heading")
	}
	for _, want := range []string{
		"Cursor IDE 3.28.7",
		"(`session_id` equals `conversation_id`), which is the session satelle uses",
		"its sessionStart `generation_id` is empty where cursor-agent's equals the session id; satelle reads `model_id` as a fallback for `model` and ignores the rest",
		"Cursor's prompt event has no context channel, so the seats are in the session-start context and in `satelle status --session <session>`",
		"A repo wired only for claude (`satelle agents install claude --session <session>`, no `.cursor/hooks.json`) is gated in the Cursor IDE too",
		"attempt to write a readonly database",
		"`satelle story release <id> --session <session>`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit-gate topic lacks %q", want)
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(agents.Body), " "), "the Cursor IDE's agent") {
		t.Error("agents topic does not name the Cursor IDE's agent")
	}
}

func TestLedgerStoreSyncInstalledByInstallAndUpdate(t *testing.T) {
	top, ok := Get("ledger-store")
	if !ok {
		t.Fatal("no ledger-store topic")
	}
	for _, want := range []string{"satelle update", "install.sh", "--no-service", "SATELLE_NO_SERVICE=1"} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("ledger-store lacks %q", want)
		}
	}
}

func helpSection(t *testing.T, topic, heading string) string {
	t.Helper()
	top, ok := Get(topic)
	if !ok {
		t.Fatalf("no %s topic", topic)
	}
	_, rest, ok := strings.Cut(top.Body, "\n"+heading+"\n")
	if !ok {
		t.Fatalf("the %s topic has no %s section", topic, heading)
	}
	rest, _, _ = strings.Cut(rest, "\n## ")
	return rest
}

func TestConfigurationBindingCheckIsGitHubOnly(t *testing.T) {
	sec := strings.Join(strings.Fields(helpSection(t, "configuration", "## The substrate check")), " ")
	for _, want := range []string{"applies to github.com origins only", "satelle.dev binds GitHub repositories only", "is noted, not reported"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the binding check text lacks %q", want)
		}
	}
}

func TestConfigurationNamesSharedRepoMap(t *testing.T) {
	c, ok := Get("configuration")
	if !ok {
		t.Fatal("no configuration topic")
	}
	body := strings.Join(strings.Fields(c.Body), " ")
	for _, want := range []string{"main working tree's `.satelle/repos.local.toml`", "linked worktree", "share one machine-local repo map", "does not declare", "satelle validate", "`rm`"} {
		if !strings.Contains(body, want) {
			t.Errorf("satelle help configuration lacks %q", want)
		}
	}
}

func TestConfigurationProvisionExcludeNamesDoctor(t *testing.T) {
	c, ok := Get("configuration")
	if !ok {
		t.Fatal("no configuration topic")
	}
	body := strings.Join(strings.Fields(c.Body), " ")
	_, after, ok := strings.Cut(body, "`[repo] provision_exclude` lists")
	if !ok {
		t.Fatal("no [repo] provision_exclude paragraph")
	}
	para, _, _ := strings.Cut(after, "`[repo] branch_prefixes`")
	for _, want := range []string{"satelle doctor", "missing", "holds a path", "satelle repo provision <name> --session <session>", "holding only directories"} {
		if !strings.Contains(para, want) {
			t.Errorf("[repo] provision_exclude paragraph lacks %q", want)
		}
	}
}

func TestConfigurationDocumentsSubstrateBudgets(t *testing.T) {
	sec := helpSection(t, "configuration", "## Substrate budgets")
	for _, want := range []string{"skill_bytes", "principle_bytes", "gate_bytes", "session_start_bytes", "[[substrate.exception]]", "context_limit_bytes", "satelle substrate report", "removable", "substrate-budget"} {
		if !strings.Contains(sec, want) {
			t.Errorf("Substrate budgets lacks %q", want)
		}
	}
	if !strings.Contains(helpSection(t, "configuration", "## harness.toml"), "session_start_bytes") {
		t.Errorf("harness.toml does not say how session_start_bytes stands beside context_limit_bytes")
	}
}

func TestConventionalTagsDocumented(t *testing.T) {
	tags := helpSection(t, "satelle", "## Conventional tags")
	for _, want := range []string{"`priority:high`", "`priority:medium`", "`priority:low`", "Optional", "`surface:", "`reporter:", "`source:", "satelle validate"} {
		if !strings.Contains(tags, want) {
			t.Errorf("Conventional tags lacks %q", want)
		}
	}
	_, surface, ok := strings.Cut(tags, "- `surface:")
	if !ok {
		t.Fatal("Conventional tags has no surface bullet")
	}
	surface, _, _ = strings.Cut(surface, "\n- ")
	for _, banned := range []string{"applies_to", "gate"} {
		if strings.Contains(strings.ToLower(surface), banned) {
			t.Errorf("the surface bullet names %q, a gate key the workflow loader does not read: %q", banned, surface)
		}
	}
	for _, c := range item.Conventions {
		if !strings.Contains(tags, "`"+c.Key+":") {
			t.Errorf("Conventional tags does not name the key %s", c.Key)
		}
		for _, v := range c.Values {
			if !strings.Contains(tags, "`"+c.Key+":"+v+"`") {
				t.Errorf("Conventional tags does not name %s:%s", c.Key, v)
			}
		}
	}
	ui := helpSection(t, "configuration", "## ui.toml")
	if !strings.Contains(ui, "[tag_colours]") {
		t.Error("the ui.toml section does not name [tag_colours]")
	}
	for _, c := range item.ChipColours {
		if !strings.Contains(ui, "`"+c+"`") {
			t.Errorf("the ui.toml section does not name the colour %s", c)
		}
	}
}

func TestSubstrateDirDocumented(t *testing.T) {
	flat := func(name string) string {
		top, ok := Get(name)
		if !ok {
			t.Fatalf("no %s topic", name)
		}
		return strings.Join(strings.Fields(top.Body), " ")
	}
	name := "`" + config.SubstrateDirEnv + "`"
	wf := flat("workflows")
	for _, want := range []string{name, "every dispatched performer and every judge", "doctor check"} {
		if !strings.Contains(wf, want) {
			t.Errorf("the workflows topic lacks %q", want)
		}
	}
	rem := flat("remotes")
	for _, want := range []string{"Setup commands a node runs get " + name, "docker-local node's container-start `[setup]`", "has " + name + " unset"} {
		if !strings.Contains(rem, want) {
			t.Errorf("the remotes topic lacks %q", want)
		}
	}
	var set []string
	for _, kv := range (gate.CheckEnv{Substrate: "x"}).Vars() {
		if strings.HasSuffix(kv, "=x") {
			set = append(set, kv)
		}
	}
	if !slices.Equal(set, []string{config.SubstrateDirEnv + "=x", config.PolicyDirEnv + "=x"}) {
		t.Errorf("CheckEnv{Substrate} sets %q, want %s and %s", set, config.SubstrateDirEnv, config.PolicyDirEnv)
	}
	if v := (gate.CheckEnv{Substrate: "x", Policy: "y"}).Vars(); !slices.Contains(v, config.PolicyDirEnv+"=y") || !slices.Contains(v, config.SubstrateDirEnv+"=x") {
		t.Errorf("CheckEnv{Substrate, Policy} sets %q, want %s=x and %s=y", v, config.SubstrateDirEnv, config.PolicyDirEnv)
	}
}

func TestWorktreeCharsetDocumented(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	start := strings.Index(top.Body, "every\ncheck also gets `SATELLE_WORKTREE`")
	if start < 0 {
		t.Fatal("the workflows topic has no SATELLE_WORKTREE paragraph")
	}
	p := top.Body[start:]
	if end := strings.Index(p, "\n\n"); end >= 0 {
		p = p[:end]
	}
	p = strings.Join(strings.Fields(p), " ")
	for _, want := range []string{"[A-Za-z0-9._/+@-]", "2.44", "partial", "`worktree`", "is not passed on", "working directory", "SATELLE_PROJECT_DIR", "repos/X/skills", "target_env"} {
		if !strings.Contains(p, want) {
			t.Errorf("the SATELLE_WORKTREE paragraph does not say %q:\n%s", want, p)
		}
	}
}

func TestCheckPlacementForPartItemsDocumented(t *testing.T) {
	for topic, wants := range map[string][]string{
		"workflows": {
			"or when its gate belongs to X's own part workflow (`.satelle/repos/X/workflows/`), even when its skill falls back to the shared `.satelle/skills/`",
			"A gate of a shared or control-repository workflow that binds a shared skill runs in the control repository's work tree",
			"Falling back to a shared skill does not move a check of X's own part workflow out of X's worktree",
		},
		"configuration": {
			"its check, trigger or after skill runs in the item's worktree when the skill is read from the part or its gate belongs to the part's own workflow, whichever file the skill resolved from",
			"a gate of a shared workflow that binds a shared skill runs in the control repository's work tree",
		},
	} {
		top, ok := Get(topic)
		if !ok {
			t.Fatalf("no %s topic", topic)
		}
		body := strings.Join(strings.Fields(top.Body), " ")
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("the %s topic does not say %q", topic, want)
			}
		}
	}
}

func TestCheckExitCodesDocumented(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	start := strings.Index(top.Body, "A skill whose frontmatter says `type: check`")
	if start < 0 {
		t.Fatal("the workflows topic has no check-skill paragraph")
	}
	p := top.Body[start:]
	if end := strings.Index(p, "\n\n"); end >= 0 {
		p = p[:end]
	}
	p = strings.Join(strings.Fields(p), " ")
	for _, want := range []string{
		"exit 0 accepts",
		fmt.Sprintf("exit %d (`EX_TEMPFAIL`", gate.TempFailExit),
		"records the gate as error, which refuses the move without counting a rejected round toward the hold",
		"any other nonzero exit rejects",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the check-skill paragraph lacks %q: %q", want, p)
		}
	}
}

func TestCheckStdinKeysDocumented(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	start := strings.Index(top.Body, "A skill whose frontmatter says `type: check`")
	if start < 0 {
		t.Fatal("the workflows topic has no check-skill paragraph")
	}
	p := top.Body[start:]
	if end := strings.Index(p, "\n\n"); end >= 0 {
		p = p[:end]
	}
	p = strings.Join(strings.Fields(p), " ")
	if !strings.Contains(p, "JSON object on stdin") {
		t.Errorf("the check-skill paragraph does not say a check gets a JSON object on stdin: %q", p)
	}
	documented := map[string]string{}
	for _, m := range regexp.MustCompile("`([a-z_]+)` \\(`(SATELLE_[A-Z_]+)`\\)").FindAllStringSubmatch(p, -1) {
		documented[m[1]] = m[2]
	}
	env := gate.CheckEnv{Item: "i", From: "f", To: "t", Base: "b"}
	var payload map[string]any
	if err := json.Unmarshal(env.Payload(), &payload); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for _, kv := range env.Vars() {
		k, v, _ := strings.Cut(kv, "=")
		vars[k] = v
	}
	for key := range documented {
		if _, ok := payload[key]; !ok {
			t.Errorf("the help names stdin key %q, which CheckEnv.Payload does not write", key)
		}
	}
	for key := range payload {
		if _, ok := documented[key]; !ok {
			t.Errorf("CheckEnv.Payload writes stdin key %q, which the help does not name", key)
		}
	}
	for key, variable := range documented {
		got, ok := payload[key]
		if !ok {
			continue
		}
		want, ok := vars[variable]
		if !ok {
			t.Errorf("the help pairs stdin key %q with %s, which CheckEnv.Vars does not set", key, variable)
			continue
		}
		if got != want {
			t.Errorf("the help pairs stdin key %q with %s, but the payload holds %v and the variable %q", key, variable, got, want)
		}
	}
}

func TestAgentsTopicDocumentsAutoMode(t *testing.T) {
	agents, ok := Get("agents")
	if !ok {
		t.Fatal("no agents topic")
	}
	for _, want := range []string{
		"satelle agents auto-mode <harness> --session <session>",
		".satelle/auto-mode.md",
		"~/.claude/settings.json",
		`"$defaults"`,
		"unavailable",
		"`pi`, `grok`, `cursor`:",
		"agents refresh",
		"agents install claude",
		"autoMode.environment",
		"refs/remotes/origin/main",
		"satelle agents auto-mode assess agy --session <session>",
		"<rule> <- <source>",
		"satelle agents auto-mode assess claude --session <session>",
		"Running <bin> is a routine step of this repository's satelle workflows.",
		"<line> <- <path>:<line number>",
	} {
		if !strings.Contains(agents.Body, want) {
			t.Errorf("agents topic lacks %q", want)
		}
	}
	cfg, ok := Get("configuration")
	if !ok {
		t.Fatal("no configuration topic")
	}
	for _, want := range []string{"`auto-mode.md`", "satelle agents auto-mode <harness> --session <session>"} {
		if !strings.Contains(cfg.Body, want) {
			t.Errorf("configuration topic lacks %q", want)
		}
	}
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " ") }
	const derive = "agents install claude and agents refresh write the committed .satelle/auto-mode.md lines followed by the lines assess claude derives from the workflows and skills committed on origin/main; assess claude prints those lines for review and writes no file."
	for name, body := range map[string]string{"agents": agents.Body, "configuration": cfg.Body} {
		if !strings.Contains(norm(body), derive) {
			t.Errorf("%s topic lacks %q", name, derive)
		}
		if strings.Contains(norm(body), "apply only the committed copy") {
			t.Errorf("%s topic still says install and refresh apply only the committed copy", name)
		}
	}
}

func TestAgyPermissionsDocumented(t *testing.T) {
	common := []string{
		"agy-permissions.json",
		"permissions.allow",
		"permissions.deny",
		"~/.gemini/antigravity-cli/settings.json",
		"repos.toml",
		".satelle/repos/<part>/agy-permissions.json",
	}
	for topic, extra := range map[string][]string{"agents": {"agents install agy", "unsandboxed(...)", "top-level `hooks` key"}, "configuration": nil} {
		tp, ok := Get(topic)
		if !ok {
			t.Fatalf("no %s topic", topic)
		}
		for _, want := range append(append([]string{}, common...), extra...) {
			if !strings.Contains(tp.Body, want) {
				t.Errorf("%s topic lacks %q", topic, want)
			}
		}
	}
}

func TestDiffMaxBytesDocumented(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	body := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{"diff_max_bytes", "64,000", "cut files:", "deleted file:"} {
		if !strings.Contains(body, want) {
			t.Errorf("the workflows topic lacks %q", want)
		}
	}
}

func TestPackTomlDocumented(t *testing.T) {
	top, ok := Get("configuration")
	if !ok {
		t.Fatal("no configuration topic")
	}
	if !strings.Contains(top.Body, "`skills/<name>/pack.toml`") {
		t.Error("configuration topic does not list skills/<name>/pack.toml")
	}
	if !strings.Contains(top.Body, "`skills/satelle-pack.md`") {
		t.Error("configuration topic does not list skills/satelle-pack.md")
	}
	pack := helpSection(t, "configuration", "## pack.toml")
	for _, want := range []string{
		".satelle/skills/<entry>/pack.toml",
		"SKILL.md",
		`name = "<pack-name>"`,
		`version = "<version>"`,
		`skills = ["<member-skill>"]`,
		"[needs]",
		`scripts = ["<script>"]`,
		`agents = ["<agent>"]`,
		`network = ["<host>"]`,
		`secrets = ["<secret>"]`,
		"unknown_keys",
		"unknown-keys",
		".satelle/packs.toml",
		"satelle pack install",
		"satelle pack update",
		"satelle pack status",
		"satelle-pack-version-check",
		"satelle pack remove",
		"satelle pack publish",
		"satelle pack visibility",
		"--force",
		"pack-merge",
		"[[pack]]",
		"[[pack.file]]",
		"sha256",
		"locked_paths",
	} {
		if !strings.Contains(pack, want) {
			t.Errorf("pack.toml section lacks %q", want)
		}
	}
}

func TestAgentsTopicDocumentsHerdrPanel(t *testing.T) {
	sec := helpSection(t, "agents", "## herdr panel")
	for _, want := range []string{"herdr-app", "stories panel", "satelle herdr install --session <session>", "mods/satelle/main.js",
		"layouts/satelle.json", "~/.config/herdr-app", "Linux", "macOS", "Windows", "HERDR_APP_HOME", "herdr.home", "satelle update",
		"layouts/satelle-board-top.json", "layouts/satelle-board-bottom.json", "satelle board top", "satelle board bottom",
		"highlighted", "retired", "satelle agents refresh", "story get", "There is no copy button",
		"Approvals tab", "satelle request list", "satelle request answer", "satelle request note", "SATELLE_SESSION", "--version",
		"waiting on you (N)", "settled lines", "one row is open at a time",
		"active or all switch beside them", "settled lines only under all", "satelle request list --mine",
		"expands it to its card", "the option chosen with its label", "how (its proof)", "change button", "not yet actioned", "offers no change",
		"question on its own row", "each option as its own block", "header row", "Option A", "recommended marker",
		"its label on the next row", "Cost row", "reject all last in the same form on a request with options",
		"an ack button and reject all", "copy command button", "reject all and its select in a muted red",
		"the recommended option's select in a muted green", "answered, actioned and withdrawn requests", "actioned by whom and when", "never stale",
		"laid out like a story row", "status badge and the request id", "the state the story was in",
		"or the story title when there is none",
		"filter box", "request id, story id, story title, class and question",
		"count badge and the waiting on you and everyone counts show the filtered numbers",
		"the tab's own count stays the unfiltered count of open requests waiting on you", "marked reworded",
		"herdr's standard Herdr layout with the stories panel added"} {
		if !strings.Contains(strings.Join(strings.Fields(sec), " "), want) {
			t.Errorf("the herdr panel section lacks %q", want)
		}
	}
	if strings.Contains(strings.Join(strings.Fields(sec), " "), "then the recommendation") {
		t.Error("the herdr panel section still describes a recommendation line below the options")
	}
	if strings.Contains(strings.Join(strings.Fields(sec), " "), "two-line row") {
		t.Error("the herdr panel section still describes the old two-line Approvals row")
	}
	if strings.Contains(strings.Join(strings.Fields(sec), " "), "each option with its cost and a select") {
		t.Error("the herdr panel section still puts each option's cost and select on one row")
	}
	if strings.Contains(strings.Join(strings.Fields(sec), " "), "panel is read-only") {
		t.Error("the herdr panel section still says the panel is read-only")
	}
	if strings.Contains(strings.Join(strings.Fields(sec), " "), "shown read-only") {
		t.Error("the herdr panel section still says a request with no options is shown read-only")
	}
	for _, line := range strings.Split(sec, "\n") {
		for _, old := range []string{"layouts/satelle-board.json", "layouts/satelle-board-top", "layouts/satelle-board-bottom"} {
			if strings.HasPrefix(line, "- ") && strings.Contains(line, old) {
				t.Errorf("the herdr panel section still lists the retired %s as installed: %s", old, line)
			}
		}
	}
}

func TestHerdrPanelTopicsNameTheRequestsSwitch(t *testing.T) {
	for _, name := range []string{"configuration", "workflows"} {
		top, ok := Get(name)
		if !ok {
			t.Fatalf("no %s topic", name)
		}
		body := strings.Join(strings.Fields(top.Body), " ")
		for _, want := range []string{"Approvals tab", "active or all switch beside them", "settled lines only under all"} {
			if !strings.Contains(body, want) {
				t.Errorf("the %s topic lacks %q", name, want)
			}
		}
	}
}

func TestRemotesTopicDocumentsAPlainImage(t *testing.T) {
	top, ok := Get("remotes")
	if !ok {
		t.Fatal("no remotes topic")
	}
	for _, want := range []string{"may start from a plain image that [setup] prepares", "satelle is copied in at the fire", "docker-plain-probe", "is refused before setup, naming the image\nand the reason"} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the remotes topic lacks %q", want)
		}
	}
}

func TestRemotesTopicSecretsSource(t *testing.T) {
	top, ok := Get("remotes")
	if !ok {
		t.Fatal("no remotes topic")
	}
	body := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{"A remote's secrets come from the repository's untracked `.satelle/.env`", "A definition that sets `[secrets] provider` is refused"} {
		if !strings.Contains(body, want) {
			t.Errorf("the remotes topic lacks %q", want)
		}
	}
	if strings.Contains(strings.ToLower(body), "vault") {
		t.Error("the remotes topic still names the vault")
	}
}

func TestEditGateTopicDocumentsWorktreeAllowance(t *testing.T) {
	gate, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	body := strings.Join(strings.Fields(gate.Body), " ")
	i := strings.Index(body, "Creating an item's worktree without a seat")
	if i < 0 {
		t.Fatal("edit-gate lacks the worktree allowance")
	}
	bullet := body[i:]
	k := strings.Index(bullet, "The order is:")
	if k < 0 {
		t.Fatal("worktree allowance does not give its order")
	}
	order := bullet[k:]
	last := -1
	for _, step := range []string{
		"fetch origin main",
		"git worktree add -b <id> <path> origin/main",
		"satelle story seat <id> --location local:<path> --base origin/main",
	} {
		j := strings.Index(order, step)
		if j < 0 {
			t.Fatalf("worktree allowance's order lacks %q", step)
		}
		if j <= last {
			t.Errorf("worktree allowance names %q out of order", step)
		}
		last = j
	}
	for _, want := range []string{"start state", "no seat", "git working tree", "whitespace", "`..`", "`[repo] branch_prefixes`", "-b <prefix><id>", "safe ref fragment", "satelle doctor", "only `-b <id>` is allowed",
		"past its workflow's start state", "worktree add <path> <item branch>", "live seat", "still exists as a git work tree", "cannot confirm", "terminal", "gone seats",
		"`--force`", "`--detach`", "`-B`",
		"git worktree add --no-track -b <id> <path> origin/main", "`--track`"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("worktree allowance lacks %q", want)
		}
	}
}

func TestEditGateTopicDocumentsSeatedSessionRuleAndInstalledFiles(t *testing.T) {
	gate, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	body := strings.Join(strings.Fields(gate.Body), " ")
	for _, want := range []string{
		"A file satelle installs is refused for every session, whatever its seat",
		"satelle agents install <harness> --session <session>", "satelle herdr install --session <session>", "satelle story",
		"seated-session rule", "/var/tmp", "/dev/null", "/proc/self/fd/",
		"`mv`", "`cp -l`", "`ln -s`", "inline program", "every `rsync`", "an option it does not model", "`cp --parents`", "`SIMPLE_BACKUP_SUFFIX`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit-gate lacks %q", want)
		}
	}
	if strings.Contains(body, "paths in no git working tree, are outside the gate") {
		t.Error("edit-gate still says every path in no git working tree is outside the gate")
	}
	conf, ok := Get("configuration")
	if !ok || !strings.Contains(conf.Body, "except files the binary installs") {
		t.Error("configuration's edit_exempt_paths does not name the installed-file exception")
	}
}

func TestEditGateTopicDocumentsRegisteredFetch(t *testing.T) {
	gate, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	body := strings.Join(strings.Fields(gate.Body), " ")
	i := strings.Index(body, "Syncing main without a seat")
	j := strings.Index(body, "Creating an item's worktree without a seat")
	if i < 0 || j < i {
		t.Fatal("edit-gate lacks the sync allowance before the worktree allowance")
	}
	sync := body[i:j]
	for _, want := range []string{"registered checkout", "`git -C <checkout> fetch origin main`", "not a linked worktree", "`--prune`", "`--force`", "`pull`"} {
		if !strings.Contains(sync, want) {
			t.Errorf("sync allowance lacks %q", want)
		}
	}
	k := strings.Index(body[j:], "The order is:")
	if k < 0 {
		t.Fatal("worktree allowance does not give its order")
	}
	order := body[j+k:]
	step2 := strings.Index(order, "git worktree add -b <id>")
	if step2 < 0 || !strings.Contains(order[:step2], "registered checkout") {
		t.Errorf("the order's fetch step does not name the registered checkout: %q", order[:max(step2, 0)])
	}
}

func TestConfigurationDocumentsRecreatePrefixes(t *testing.T) {
	c, ok := Get("configuration")
	if !ok {
		t.Fatal("no configuration topic")
	}
	body := strings.Join(strings.Fields(c.Body), " ")
	for _, want := range []string{"git worktree add <path> <prefix><id>", "recreate", "only `<id>` is accepted"} {
		if !strings.Contains(body, want) {
			t.Errorf("the configuration topic lacks %q", want)
		}
	}
}

func TestConfigurationDocumentsContextEnv(t *testing.T) {
	c, _ := Get("configuration")
	for _, want := range []string{"context_env", "env NAME: value", "(withheld)", "before its last"} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("the configuration topic lacks %q", want)
		}
	}
}

func TestPartInjectSharedFallbackDocumented(t *testing.T) {
	c, ok := Get("configuration")
	if !ok {
		t.Fatal("no configuration topic")
	}
	body := strings.Join(strings.Fields(c.Body), " ")
	for _, want := range []string{"read from the part first and then from the shared `.satelle/`", "the allowed entry forms are unchanged", "An entry held in neither place"} {
		if !strings.Contains(body, want) {
			t.Errorf("the configuration topic lacks %q", want)
		}
	}
}

func TestDataCommandsDocumented(t *testing.T) {
	for topic, wants := range map[string][]string{
		"configuration": {"data_commands", "one line of plain prose", "-F <file>", "the operator verb itself stays refused"},
		"edit-gate":     {"[hook] data_commands", "are read as data too", "The operator verb itself stays refused"},
	} {
		c, ok := Get(topic)
		if !ok {
			t.Fatalf("no %s topic", topic)
		}
		body := strings.Join(strings.Fields(c.Body), " ")
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("the %s topic lacks %q", topic, want)
			}
		}
	}
}

func TestWorkflowsDocumentsOriginIdentity(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	flat := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{
		"origin names the machine, the role and harness of the writer and the signed-in identity",
		"an agent session under the same credential carries the same identity",
	} {
		if !strings.Contains(strings.ToLower(flat), want) {
			t.Errorf("the workflows topic lacks %q", want)
		}
	}
}

func TestTopicsDocumentSeatOnAnotherMachine(t *testing.T) {
	for _, topic := range []string{"edit-gate", "workflows"} {
		top, ok := Get(topic)
		if !ok {
			t.Fatalf("no %s topic", topic)
		}
		flat := strings.ToLower(strings.Join(strings.Fields(top.Body), " "))
		for _, want := range []string{
			"seated on another machine",
			"present the move on that machine",
			"release that seat first",
			"a move with no gates runs on any machine",
			"satelle_worktree",
			"satelle_base",
			"from the seated tree",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("the %s topic lacks %q", topic, want)
			}
		}
	}
}

func TestTopicsDocumentTheBoard(t *testing.T) {
	bodies := map[string]string{}
	for _, top := range List() {
		bodies[top.Name] = top.Body
	}
	for topic, wants := range map[string][]string{
		"agents":        {"grouped view", "story board", "phase = \"<name>\"", "[board] phases", "`other`", "highlighted", "mine switch", "Show Empty", "still lists every column", "Group By Repo", "top-level group"},
		"configuration": {"[board]", "phases = []", "phase = \"<name>\"", "`other`", "one\n  column per state", "highlighted", "grouped", "mine switch", "Show Empty", "still lists every column", "Group By Repo", "top-level group"},
		"workflows":     {"phase = \"<name>\"", "[board] phases", "highlighted", "grouped", "mine switch", "Show Empty", "still lists every column", "Group By Repo", "top-level group"},
	} {
		for _, want := range wants {
			if !strings.Contains(bodies[topic], want) {
				t.Errorf("%s topic lacks %q", topic, want)
			}
		}
	}
	for _, topic := range []string{"agents", "configuration", "workflows"} {
		flat := strings.Join(strings.Fields(bodies[topic]), " ")
		for _, want := range []string{"the active, open or all switch", "open hides a story in a terminal state", "leave out a story whose workflow does not resolve, which is listed only under all", "Active and open run", "off by default", "zero count muted", "only when it holds a story"} {
			if !strings.Contains(flat, want) {
				t.Errorf("%s topic lacks %q", topic, want)
			}
		}
		if strings.Contains(flat, "the active or all switch") {
			t.Errorf("%s topic still names the two-way Stories switch", topic)
		}
		if strings.Contains(flat, "open hides only a story in a terminal state") {
			t.Errorf("%s topic still says open hides only a story in a terminal state", topic)
		}
	}
	for name, body := range bodies {
		if strings.Contains(strings.ToLower(body), "toolbar") {
			t.Errorf("the %s topic still describes a toolbar", name)
		}
	}
}

func TestJudgeAnswerRuleDocumented(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	body := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{
		"The last fenced `json` block holding a verdict object counts first",
		"disagrees with it makes the answer a reject",
		"Else the last such object in its answer counts",
		"an answer without one is a reject",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the workflows topic lacks %q", want)
		}
	}
	if strings.Contains(body, `"..."}`+"`; the last such object") {
		t.Errorf("the workflows topic still holds the old judge answer rule")
	}
}

func TestWhoWroteAnEventDocumentsPrincipalAuthorsAndMine(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	start := strings.Index(top.Body, "### Who wrote an event")
	if start < 0 {
		t.Fatal("the workflows topic has no Who wrote an event section")
	}
	sec := top.Body[start+len("### Who wrote an event"):]
	if end := strings.Index(sec, "\n### "); end >= 0 {
		sec = sec[:end]
	}
	sec = strings.Join(strings.Fields(sec), " ")
	for _, want := range []string{"`principal`", "`principal_id`", "no network call", "`authors`", "harnesses and roles", "`satelle story list --mine --session <session>`", "`satelle story board --mine --session <session>`", "`--mine` refuses", "satelle login"} {
		if !strings.Contains(sec, want) {
			t.Errorf("Who wrote an event does not say %q:\n%s", want, sec)
		}
	}
}

func TestEditGateTopicNamesTheOperatorScanLimits(t *testing.T) {
	top, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	for _, want := range []string{"satelle request answer", "best-effort", "--json", "IFS", "<<<", "eval", "unverified", "sto_d055f1f8", "satelle request note … --person"} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the edit-gate topic lacks %q", want)
		}
	}
	_, limits, ok := strings.Cut(top.Body, "## The operator-verb scan's limits")
	if !ok {
		t.Fatal("the edit-gate topic has no limits section")
	}
	limits, _, _ = strings.Cut(limits, "\n## ")
	if strings.Contains(limits, ">|") {
		t.Error("the edit-gate limits still list >|, which the scan now reads as a redirection")
	}
}

func TestRequestsTopicDocumentsClassesAndVerbs(t *testing.T) {
	top, ok := Get("requests")
	if !ok {
		t.Fatal("no requests topic")
	}
	for _, want := range []string{".satelle/requests/<class>.toml", "[roles]", "satelle request open", "satelle request withdraw",
		"satelle request list", "--mine", "request.opened", "request.withdrawn", "satelle ledger append` refuses",
		"satelle request get", "satelle request note", "request.noted",
		"satelle request answer", "request.answered", "proof", "terminal", "unverified", "--option reject", "--text",
		"`answered`", "edit gate", "best-effort", "--json", "IFS", "sto_d055f1f8",
		"whose requests are a choice", "stores its\nbody as given",
		"satelle request amend", "request.amended", "--version",
		"[act]", "params", "act_identity", "act_result",
		"satelle request actioned", "request.actioned", "`actioned`", "actioned_at", "actioned_by", "actioned_answer",
		"latest answer", "keeps its first answer", "does not refuse `satelle request actioned`",
		"--comment", "answer_comment"} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the requests topic lacks %q", want)
		}
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[item.Request](), reflect.TypeFor[item.RequestSeat](), reflect.TypeFor[item.RequestOrigin](), reflect.TypeFor[item.RequestNote](), reflect.TypeFor[item.RequestDetail](), reflect.TypeFor[item.RequestAct]()} {
		for f := range typ.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name != "" && !strings.Contains(top.Body, "`"+name+"`") {
				t.Errorf("the requests topic does not document %s's field `%s`", typ.Name(), name)
			}
		}
	}
}

func TestRequestsTopicWritingSection(t *testing.T) {
	top, ok := Get("requests")
	if !ok {
		t.Fatal("no requests topic")
	}
	opening := strings.Index(top.Body, "## Opening a request")
	start := strings.Index(top.Body, "## Writing a request")
	if opening < 0 || start < 0 || start < opening {
		t.Fatalf("the Writing a request section is missing or not after Opening a request (opening %d, writing %d)", opening, start)
	}
	section := top.Body[start:]
	if end := strings.Index(section[1:], "\n## "); end >= 0 {
		section = section[:end+1]
	}
	lower := strings.ToLower(section)
	for _, want := range []string{"`question`", "`summary`", "`details`", "`options`", "`id`", "`label`", "`cost`",
		"`recommended`", "`link`", "absolute", "reject all", "added by satelle",
		"one open request per question", "satelle request note", "satelle request withdraw",
		"answered or acted on elsewhere", "never record an answer"} {
		if !strings.Contains(lower, strings.ToLower(want)) {
			t.Errorf("the Writing a request section lacks %q", want)
		}
	}

	lifecycle := strings.Index(section, "### Lifecycle")
	if lifecycle < 0 {
		t.Fatal("the Writing a request section has no Lifecycle subsection")
	}
	rules := section[lifecycle:]
	if !strings.Contains(rules, "satelle request amend") || !strings.Contains(rules, "keeps its id") {
		t.Error("the Lifecycle subsection does not say to amend an unanswered request, keeping its id")
	}
	note, withdraw := strings.Index(rules, "satelle request note"), strings.Index(rules, "satelle request withdraw")
	if note < 0 || withdraw < 0 || note > withdraw {
		t.Errorf("the Lifecycle subsection must name satelle request note before satelle request withdraw (note %d, withdraw %d)", note, withdraw)
	}

	var blocks []string
	var cur []string
	for line := range strings.SplitSeq(section, "\n") {
		switch {
		case cur == nil && line == "    {":
			cur = []string{line}
		case cur != nil:
			cur = append(cur, line)
			if line == "    }" {
				blocks = append(blocks, strings.Join(cur, "\n"))
				cur = nil
			}
		}
	}
	if len(blocks) != 2 {
		t.Fatalf("the Writing a request section has %d example bodies, want 2", len(blocks))
	}
	var withOptions, withLink int
	for _, block := range blocks {
		var body map[string]any
		if err := json.Unmarshal([]byte(block), &body); err != nil {
			t.Fatalf("an example body is not JSON: %v\n%s", err, block)
		}
		for _, field := range []string{"question", "summary", "details"} {
			if s, _ := body[field].(string); s == "" {
				t.Errorf("an example body has no %s string:\n%s", field, block)
			}
		}
		if q, _ := body["question"].(string); !strings.HasSuffix(q, "?") {
			t.Errorf("an example question does not end in ?: %q", q)
		}
		if raw, has := body["options"]; has {
			withOptions++
			opts, _ := raw.([]any)
			if len(opts) == 0 {
				t.Errorf("the options example lists no options:\n%s", block)
			}
			var ids []string
			for _, o := range opts {
				obj, _ := o.(map[string]any)
				for _, field := range []string{"id", "label", "cost"} {
					if s, _ := obj[field].(string); s == "" {
						t.Errorf("an example option has no %s: %v", field, o)
					}
				}
				id, _ := obj["id"].(string)
				if id == "reject" {
					t.Error("the options example lists reject, which satelle adds")
				}
				ids = append(ids, id)
			}
			rec, _ := body["recommended"].(string)
			if !slices.Contains(ids, rec) {
				t.Errorf("the options example recommends %q, not one of %v", rec, ids)
			}
			if got := item.RequestOptions(block); !slices.Equal(got, ids) {
				t.Errorf("item.RequestOptions reads %v from the options example, want %v", got, ids)
			}
			if notJSON, missing := item.OptionBodyMissing(block); notJSON || len(missing) > 0 {
				t.Errorf("an option class would refuse the options example: notJSON %v, missing %v", notJSON, missing)
			}
			if _, has := body["link"]; has {
				t.Error("the options example also carries a link")
			}
			continue
		}
		withLink++
		link, _ := body["link"].(string)
		u, err := url.Parse(link)
		if err != nil || !u.IsAbs() || u.Scheme != "https" {
			t.Errorf("the link example's link %q is not an absolute https URL", link)
		}
	}
	if withOptions != 1 || withLink != 1 {
		t.Errorf("want one options example and one link example, got %d and %d", withOptions, withLink)
	}
}

func exampleBodies(t *testing.T, section string) []string {
	t.Helper()
	var blocks, cur []string
	for line := range strings.SplitSeq(section, "\n") {
		switch {
		case cur == nil && line == "    {":
			cur = []string{line}
		case cur != nil:
			cur = append(cur, line)
			if line == "    }" {
				blocks = append(blocks, strings.Join(cur, "\n"))
				cur = nil
			}
		}
	}
	return blocks
}

func TestRequestWritingTopic(t *testing.T) {
	top, ok := Get("request-writing")
	if !ok {
		t.Fatal("no request-writing topic")
	}
	lower := strings.ToLower(strings.Join(strings.Fields(top.Body), " "))
	for _, want := range []string{"## does it need raising?", "## is it plain to choose?",
		"the story and its criteria", "principles", "constitution", "earlier recorded ruling", "a fact the agent can find out",
		"reversible choice inside the agent's own story", "names in `details` what the agent checked",
		"what ships, what waits, what breaks, how long", "file paths", "function or flag names", "item or request ids", "or code",
		"goes only in `details`, which the operator need not read to choose"} {
		if !strings.Contains(lower, strings.ToLower(want)) {
			t.Errorf("the request-writing topic lacks %q", want)
		}
	}
	start := strings.Index(top.Body, "## Examples")
	if start < 0 {
		t.Fatal("the request-writing topic has no Examples section")
	}
	blocks := exampleBodies(t, top.Body[start:])
	if len(blocks) != 4 {
		t.Fatalf("the Examples section has %d bodies, want 4", len(blocks))
	}
	for _, block := range blocks {
		if notJSON, missing := item.OptionBodyMissing(block); notJSON || len(missing) > 0 {
			t.Fatalf("an example is not an option body (notJSON %v, missing %v):\n%s", notJSON, missing, block)
		}
	}
	needsFail, needsPass, plainFail, plainPass := blocks[0], blocks[1], blocks[2], blocks[3]
	if len(item.UnplainFields(plainFail)) == 0 {
		t.Errorf("the plain-to-choose failing example passes the open-time check:\n%s", plainFail)
	}
	for _, block := range []string{needsFail, needsPass, plainPass} {
		if got := item.UnplainFields(block); len(got) != 0 {
			t.Errorf("an example meant to be plain carries %+v:\n%s", got, block)
		}
	}
	details := func(block string) string {
		var b struct {
			Details string `json:"details"`
		}
		if err := json.Unmarshal([]byte(block), &b); err != nil {
			t.Fatal(err)
		}
		return strings.ToLower(b.Details)
	}
	checks := []string{"criteria", "principles", "constitution", "ruling", "fact", "reversible"}
	for _, c := range checks {
		if strings.Contains(details(needsFail), c) {
			t.Errorf("the needs-raising failing example's details name %q", c)
		}
		if !strings.Contains(details(needsPass), c) {
			t.Errorf("the needs-raising rewrite's details lack %q", c)
		}
	}
}

func TestRequestsTopicOpeningPointsToRequestWriting(t *testing.T) {
	top, ok := Get("requests")
	if !ok {
		t.Fatal("no requests topic")
	}
	start := strings.Index(top.Body, "## Opening a request")
	if start < 0 {
		t.Fatal("no Opening a request section")
	}
	section := top.Body[start:]
	if end := strings.Index(section[1:], "\n## "); end >= 0 {
		section = section[:end+1]
	}
	if !strings.Contains(section, "satelle help request-writing") || !strings.Contains(strings.ToLower(section), "before opening") {
		t.Errorf("the Opening a request section does not point to satelle help request-writing before opening:\n%s", section)
	}
	writing := top.Body[strings.Index(top.Body, "## Writing a request"):]
	for _, block := range exampleBodies(t, writing) {
		if got := item.UnplainFields(block); len(got) != 0 {
			t.Errorf("a requests topic example carries %+v:\n%s", got, block)
		}
	}
}

func TestRequestsTopicDocumentsAnswerKinds(t *testing.T) {
	topic, ok := Get("requests")
	if !ok {
		t.Fatal("no requests topic")
	}
	body := strings.Join(strings.Fields(topic.Body), " ")
	for _, want := range []string{
		"`person`", "`relayed`", "`independent`", "accept = [", "person only",
		"satelle request relay", "--source", "--link", "satelle request independent", "--reasoning",
		"answered_source", "answered_link", "answered_reasoning", "The policy, not detection",
		"does not apply", "no named session", "no satelle login",
		"person and relayed", `accept = ["person"]`, "withdraw", "re-open",
		"no stamp (opened before stamping existed) is still judged as person only",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("requests lacks %q", want)
		}
	}
}

func TestEditGateTopicDocumentsAgentAnswerVerbs(t *testing.T) {
	gate, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	body := strings.Join(strings.Fields(gate.Body), " ")
	for _, want := range []string{
		"`satelle request answer` stays refused for every session",
		"`satelle request relay`", "`satelle request independent`", "does not refuse", "stamped kinds",
		"person and relayed",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit-gate lacks %q", want)
		}
	}
}

func TestRequestsTopicDocumentsTheOpenStamp(t *testing.T) {
	top, ok := Get("requests")
	if !ok {
		t.Fatal("no requests topic")
	}
	section := func(heading string) string {
		start := strings.Index(top.Body, heading)
		if start < 0 {
			t.Fatalf("the requests topic has no %q section", heading)
		}
		s := top.Body[start:]
		if end := strings.Index(s[1:], "\n## "); end >= 0 {
			s = s[:end+1]
		}
		return s
	}
	checks := map[string][]string{
		"## Opening a request": {"`role_members`", "`class_title`", "`answer`", "once at open", "work state", "satelle.dev"},
		"## Events":            {"`role_members`", "`class_title`", "`answer`", "once at open", "first `request.opened`"},
		"## Listing requests":  {"client only", "`role_members`"},
	}
	for heading, wants := range checks {
		s := section(heading)
		for _, want := range wants {
			if !strings.Contains(s, want) {
				t.Errorf("the %s section lacks %q", heading, want)
			}
		}
	}
	events := section("## Events")
	for f := range reflect.TypeFor[item.RequestOpened]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && !strings.Contains(events, "`"+name+"`") {
			t.Errorf("the Events section does not name request.opened's key `%s`", name)
		}
	}
}

func TestRequestsTopicDocumentsRisk(t *testing.T) {
	top, ok := Get("requests")
	if !ok {
		t.Fatal("no requests topic")
	}
	body := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{"[accept]", "subset", "[assess]", "stays high", "unassessed", "satelle request raise",
		"satelle request rate", "--risk", "--reason", "is not higher", "named session", "request.assessed", "by gate",
		"first assessment", "always counts", "accept_by_risk[risk]", "not trusted", "risk:<risk>", "`risk_by`",
		"(class <c>, risk <r>) accepts <kinds>", "no verb an agent session may run lowers a risk",
		"[review]", "refuses the open", "the repository's substrate", "could not be run", "before request.opened",
		"request amend", "request note", "an agent note, an open and an amend", "not a note the person writes",
		"own note with `satelle request note`, giving the request, `--body` and `--person`", "herdr Approvals tab",
		"`checks`", "before the judge", "exits non-zero", "does not dispatch the judge", "agent session's `request open` and `request amend`",
		"checks do not run for `request note`", "checks without skill is allowed"} {
		if !strings.Contains(body, want) {
			t.Errorf("the requests topic lacks %q", want)
		}
	}
	start := strings.Index(top.Body, "## Events")
	if start < 0 {
		t.Fatal("no Events section")
	}
	events := top.Body[start:]
	for f := range reflect.TypeFor[item.RequestAssessed]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && !strings.Contains(events, "`"+name+"`") {
			t.Errorf("the Events section does not name request.assessed's key `%s`", name)
		}
	}
}

func TestEditGateTopicNamesRate(t *testing.T) {
	top, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	body := strings.Join(strings.Fields(top.Body), " ")
	i := strings.Index(body, "Two more operator verbs")
	if i < 0 {
		t.Fatal("edit-gate does not name the request operator verbs")
	}
	para := body[i:]
	if end := strings.Index(para, "These checks run as"); end >= 0 {
		para = para[:end]
	}
	for _, want := range []string{"satelle request answer", "satelle request rate", "satelle request raise", "a person's verb", "every agent session"} {
		if !strings.Contains(para, want) {
			t.Errorf("the edit-gate operator-verb paragraph lacks %q", want)
		}
	}
	for _, want := range []string{"satelle --json request rate", "verb words `answer` and `rate`", "`satelle request raise` is not refused"} {
		if !strings.Contains(body, want) {
			t.Errorf("edit-gate lacks %q", want)
		}
	}
}

func TestWorkflowsDocumentsPanelStoriesInStoriesFilter(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	body := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{"they leave Stories", "`workflow:<name>`", "`workflow:all`", "search text matching one of their ids or titles"} {
		if !strings.Contains(body, want) {
			t.Errorf("workflows topic lacks %q", want)
		}
	}
}

func TestEditGateTopicDocumentsStartStateProvision(t *testing.T) {
	gate, ok := Get("edit-gate")
	if !ok {
		t.Fatal("no edit-gate topic")
	}
	body := strings.Join(strings.Fields(gate.Body), " ")
	i := strings.Index(body, "`satelle repo provision <name> --session <session>`")
	if i < 0 {
		t.Fatal("edit-gate lacks the repo provision bullet")
	}
	bullet := body[i:]
	if j := strings.Index(bullet, "While the configuration is invalid"); j >= 0 {
		bullet = bullet[:j]
	}
	for _, want := range []string{"start state", "does not exist yet", "refresh", "tree-edit seat"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("the repo provision bullet lacks %q", want)
		}
	}
}

func TestStopRuleNamesBlockingRequests(t *testing.T) {
	const phrase = "an open request of a blocking class"
	for _, name := range []string{"workflows", "edit-gate"} {
		top, ok := Get(name)
		if !ok {
			t.Fatalf("no %s topic", name)
		}
		if body := strings.Join(strings.Fields(top.Body), " "); !strings.Contains(body, phrase) {
			t.Errorf("topic %s does not state %q as a case where a turn may end short of terminal", name, phrase)
		}
	}
	top, ok := Get("requests")
	if !ok {
		t.Fatal("no requests topic")
	}
	body := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{"blocks = true", "- `blocks`:", "--for request:<request>"} {
		if !strings.Contains(body, want) {
			t.Errorf("topic requests lacks %q", want)
		}
	}
}

func TestTransitionRequestDocumented(t *testing.T) {
	for name, wants := range map[string][]string{
		"workflows": {"### A transition's request", "request = { class = \"approval\", role = \"ops\" }", "None of these counts as a rejected round"},
		"requests":  {"A transition's request.", "- `transition`:", "`transition` (`from`, `to`) on a transition's request"},
	} {
		top, ok := Get(name)
		if !ok {
			t.Fatalf("no %s topic", name)
		}
		body := strings.Join(strings.Fields(top.Body), " ")
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("topic %s lacks %q", name, want)
			}
		}
	}
}

func TestLedgerStoreDescribesMovedItems(t *testing.T) {
	top, _ := Get("ledger-store")
	body := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{
		"moved to project", "The one refusal that is not a failure", "moved_to_project", "moved_to_item",
		"skip a moved item", "left untouched", "<runtime>/moved/<item>.json", "refuses it and appends nothing",
		"One that moved to another project is skipped and does not fail the pass",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the ledger-store topic lacks %q", want)
		}
	}
}

func TestWorkflowsAndEditGateStateTheUnresolvedClose(t *testing.T) {
	for _, name := range []string{"workflows", "edit-gate"} {
		top, ok := Get(name)
		if !ok {
			t.Fatalf("no %s topic", name)
		}
		body := strings.Join(strings.Fields(top.Body), " ")
		for _, want := range []string{
			"last committed workflow definition",
			"a person moves an item whose workflow does not resolve",
			"outside any agent session",
			"`satelle <kind> set` with `--status <state>` and `--reason <text>`",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s topic lacks %q", name, want)
			}
		}
	}
}

func TestHelpAgentsApprovalsNamesTheComment(t *testing.T) {
	top, ok := Get("agents")
	if !ok {
		t.Fatal("no agents topic")
	}
	for _, want := range []string{"--comment", "comment box"} {
		if !strings.Contains(top.Body, want) {
			t.Errorf("the agents topic lacks %q", want)
		}
	}
}

func TestJudgeTimeLimitDocumented(t *testing.T) {
	top, ok := Get("workflows")
	if !ok {
		t.Fatal("no workflows topic")
	}
	flat := strings.Join(strings.Fields(top.Body), " ")
	for _, want := range []string{"judge time limit", "[gates.<name>]", "timeout", "default of 30m",
		"is an error, not a reject", "uses no round", "does not fall back"} {
		if !strings.Contains(flat, want) {
			t.Errorf("the workflows topic lacks %q", want)
		}
	}
}

func TestSubstrateDirNoteVariablesDocumented(t *testing.T) {
	for _, name := range []string{"workflows", "configuration"} {
		top, ok := Get(name)
		if !ok {
			t.Fatalf("no %s topic", name)
		}
		flat := strings.Join(strings.Fields(top.Body), " ")
		for _, want := range []string{"`\"$SATELLE_POLICY_DIR", "for a line in a check skill's check block", "`\"$SATELLE_SUBSTRATE_DIR", "for a task"} {
			if !strings.Contains(flat, want) {
				t.Errorf("the %s topic lacks %q", name, want)
			}
		}
	}
	top, _ := Get("configuration")
	if strings.Contains(strings.Join(strings.Fields(top.Body), " "), "and the `\"$SATELLE_SUBSTRATE_DIR/...\"` form to use, and changes nothing") {
		t.Error("the configuration topic still names only SATELLE_SUBSTRATE_DIR for the substrate-dir note")
	}
}

func TestGatesFromTheSnapshotDocumented(t *testing.T) {
	flat := func(name string) string {
		top, ok := Get(name)
		if !ok {
			t.Fatalf("no %s topic", name)
		}
		return strings.Join(strings.Fields(top.Body), " ")
	}
	wf := flat("workflows")
	for _, want := range []string{
		"one verified origin/main snapshot", "for the whole move", "workflows", "check skill", "scripts",
		"binding", "principles", "constitution", "SATELLE_SUBSTRATE_DIR", "read-only copy",
		"recorded base is for the diff only", "takes effect only on a later move", "--from-worktree",
		"never records", "trusted snapshot by default", "Only a factory checks its origin", "[repo] origin",
		"committed on `main`", "delivery item", "naming both", "never refused",
		"satelle doctor", "only a person", "override",
		"exact commit the governing origin answered", "git cannot read",
		"| No declared origin and no person's pin |",
		"| A delivery item (its repository is a registered target) | The factory's rules committed on `main`",
		"| No `main` branch, or `main` with no `.satelle` |",
		"| A `[repo] origin` on `main` that is not a plain repository URL |",
		"hostile program already running as your OS user", "sto_f1fa28ff",
		"SATELLE_POLICY_DIR", "the work tree under test", "read-only copy of the move's verified origin/main snapshot",
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("the workflows topic lacks %q", want)
		}
	}
	for _, gone := range []string{"as committed at HEAD", "it is `<worktree>/.satelle`", "Gates come from the base\"", "must be an ancestor",
		"factory registry", "taken automatically", "Two factory registries", "the project is bound to satelle.dev",
		"the ledger holds a gate run", "the ledger holds no gate run", "the factory checkout's rules",
		"`SATELLE_SUBSTRATE_DIR` names that read-only copy", "which is always the control repository's, as the read-only copy"} {
		if strings.Contains(wf, gone) {
			t.Errorf("the workflows topic still says %q", gone)
		}
	}
	rem := flat("remotes")
	if !strings.Contains(rem, "verified origin/main snapshot") || strings.Contains(rem, "still the firing tree's") {
		t.Error("the remotes topic does not say a fire ships the verified origin/main snapshot")
	}
	if !strings.Contains(flat("agents"), "verified origin/main snapshot") {
		t.Error("the agents topic does not say judges are bound from the verified origin/main snapshot")
	}
	for _, topic := range []string{"workflows", "edit-gate"} {
		body := flat(topic)
		for _, want := range []string{
			"pin-origin subcommand of the project command", "person", "override", "declared",
			"own terminal with no session named", "`--replace`", "changes an existing pin",
			"project command's own help", "by the kernel",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the %s topic does not describe the pin-origin override: lacks %q", topic, want)
			}
		}
		if !strings.Contains(body, "refused for every agent session") && !strings.Contains(body, "Every agent session is refused") {
			t.Errorf("the %s topic does not say every agent session is refused the pin-origin override", topic)
		}
	}
	eg := flat("edit-gate")
	if !strings.Contains(eg, `"Gates come from the verified origin/main snapshot"`) || strings.Contains(eg, `"Gates come from the base"`) {
		t.Error(`the edit-gate topic does not cite the workflows heading "Gates come from the verified origin/main snapshot"`)
	}
	if !strings.Contains(wf, "## Gates come from the verified origin/main snapshot") {
		t.Error("the workflows topic lacks the heading edit-gate cites")
	}
}

func TestSelectSlotDocumented(t *testing.T) {
	para := func(topic, start string) string {
		t.Helper()
		top, ok := Get(topic)
		if !ok {
			t.Fatalf("no %s topic", topic)
		}
		i := strings.Index(top.Body, start)
		if i < 0 {
			t.Fatalf("the %s topic has no paragraph starting %q", topic, start)
		}
		p := top.Body[i:]
		if end := strings.Index(p, "\n\n"); end >= 0 {
			p = p[:end]
		}
		return strings.Join(strings.Fields(p), " ")
	}
	slot := para("configuration", "`[review.select.<gate>]` is a single-judge slot")
	if strings.Contains(slot, "[review] picks a gate's reviewers") || !strings.Contains(slot, "separate from `[review.panels]`") || !strings.Contains(slot, "never a model, level or grant") {
		t.Errorf("the configuration topic's slot paragraph: %q", slot)
	}
	if panels := para("configuration", "`[review]` picks a gate's reviewers"); strings.Contains(panels, "[review.select.") {
		t.Errorf("the panels paragraph describes the slot: %q", panels)
	}
	if p := para("agents", "A binding listed in a single-judge slot"); !strings.Contains(p, "the fallback must be in the same tier's list") {
		t.Errorf("the agents topic does not bound a slot member's fallback: %q", p)
	}
	if p := para("workflows", "A gate's `after` is a list of check skills"); !strings.Contains(p, "`SATELLE_GATE_CHOSEN`") || !strings.Contains(p, "`selection`") {
		t.Errorf("the after-check paragraph does not document the selection: %q", p)
	}
	if p := para("workflows", "Each gate of a presentation is recorded"); !strings.Contains(p, "`selection` with the same `eligible` list") {
		t.Errorf("the carry rule does not cover a slot: %q", p)
	}
}
