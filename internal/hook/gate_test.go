package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	piint "github.com/bobmcallan/satelle/internal/integration/pi"
)

func newRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "init", "-q")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

func TestEditGateTable(t *testing.T) {
	root := newRepo(t)
	foreign := newRepo(t)
	linked := filepath.Join(t.TempDir(), "wt")
	gittest.Git(t, root, "worktree", "add", "-q", linked)
	linked, _ = filepath.EvalSymlinks(linked)
	plain, _ := filepath.EvalSymlinks(t.TempDir())
	temp, _ := filepath.EvalSymlinks(t.TempDir())

	seats := map[string]bool{}
	g := Gate{
		Root:      root,
		Exempt:    []string{"docs/**", "*.md"},
		Locked:    []string{"locked/**"},
		TempRoots: []string{temp},
		Grant:     func(tree string) Grant { return Grant{Tree: seats[tree]} },
	}
	type tc struct {
		name   string
		seated []string
		edit   string
		bash   string
		allow  bool
	}
	for _, c := range []tc{
		{name: "unseated edit in tree", edit: "main.go", allow: false},
		{name: "seated edit in tree", seated: []string{root}, edit: "main.go", allow: true},
		{name: "seat at another tree does not count", seated: []string{linked}, edit: "main.go", allow: false},
		{name: "exempt glob", edit: "docs/a/b.txt", allow: true},
		{name: "exempt basename glob", edit: "sub/notes.md", allow: true},
		{name: "locked even when seated", seated: []string{root}, edit: "locked/x", allow: false},
		{name: "temp dir", edit: filepath.Join(temp, "draft.txt"), allow: true},
		{name: "no working tree", edit: filepath.Join(plain, "x.txt"), allow: true},
		{name: "foreign repository fenced even when seated", seated: []string{root}, edit: filepath.Join(foreign, "x.go"), allow: false},
		{name: "linked worktree needs its own seat", seated: []string{root}, edit: filepath.Join(linked, "x.go"), allow: false},
		{name: "linked worktree seated", seated: []string{linked}, edit: filepath.Join(linked, "x.go"), allow: true},
		{name: "bash read", bash: "ls -la && cat main.go | grep x", allow: true},
		{name: "bash redirect unseated", bash: "echo hi > out.txt", allow: false},
		{name: "bash redirect seated", seated: []string{root}, bash: "echo hi > out.txt", allow: true},
		{name: "bash redirect to exempt", bash: "echo hi >> docs/log.txt", allow: true},
		{name: "bash rm in foreign repo", seated: []string{root}, bash: "rm " + filepath.Join(foreign, "x.go"), allow: false},
		{name: "bash cp into temp", bash: "cp main.go " + filepath.Join(temp, "x"), allow: true},
		{name: "bash sed -i unseated", bash: "sed -i 's/a/b/' main.go", allow: false},
		{name: "bash inline interpreter unseated", bash: `python3 -c 'open("x","w").write("y")'`, allow: false},
		{name: "bash inline interpreter seated", seated: []string{root}, bash: `python3 -c 'print(1)'`, allow: true},
		{name: "bash git read", bash: "git -C " + filepath.ToSlash(foreign) + " status", allow: true},
		{name: "bash git -C write foreign", seated: []string{root}, bash: "git -C " + filepath.ToSlash(foreign) + " commit -m x", allow: false},
		{name: "bash sh -c program judged by its writes", bash: `sh -c 'echo hi > y.txt'`, allow: false},
		{name: "bash chmod scratch file unseated", bash: "chmod +x " + filepath.Join(temp, "x.sh"), allow: true},
		{name: "bash chmod repo file unseated", bash: "chmod +x main.go", allow: false},
	} {
		t.Run(c.name, func(t *testing.T) {
			clear(seats)
			for _, s := range c.seated {
				seats[s] = true
			}
			var v Verdict
			if c.bash != "" {
				v = g.Bash(c.bash, root)
			} else {
				v = g.Edit(c.edit)
			}
			if v.Allow != c.allow {
				t.Fatalf("allow = %v, want %v (%s)", v.Allow, c.allow, v.Reason)
			}
			if !v.Allow && !strings.HasPrefix(v.Reason, "satelle") && !strings.HasPrefix(v.Reason, "an inline program") {
				t.Errorf("deny reason does not explain itself: %q", v.Reason)
			}
		})
	}
}

func TestEditGateAttachmentsOnly(t *testing.T) {
	root := newRepo(t)
	temp, _ := filepath.EvalSymlinks(t.TempDir())
	var grant Grant
	g := Gate{
		Root:      root,
		Exempt:    []string{"docs/**", "*.md"},
		Locked:    []string{"secrets/**"},
		TempRoots: []string{temp},
		Grant:     func(string) Grant { return grant },
	}
	plan := Grant{AttachOnly: true, Item: "sto_1", State: "st-plan"}
	both := plan
	both.Tree = true
	unread := plan
	unread.Unread = "flow.toml: syntax error"
	type tc struct {
		name   string
		grant  Grant
		edit   string
		bash   string
		allow  bool
		want   []string
		reject []string
	}
	attach := []string{"st-plan", "sto_1", "produces an attachment", "`satelle <kind> attach <id> --name <name> --file <file> --session <session>`", "`satelle help edit-gate --session <session>`"}
	for _, c := range []tc{
		{name: "edit refused", grant: plan, edit: "main.go", want: attach},
		{name: "shell redirect refused", grant: plan, bash: "echo hi > out.txt", want: attach},
		{name: "exempt path refused", grant: plan, edit: "docs/a/b.txt", want: attach},
		{name: "exempt basename refused", grant: plan, edit: "sub/notes.md", want: attach},
		{name: "exempt shell redirect refused", grant: plan, bash: "echo hi >> docs/log.txt", want: attach},
		{name: "locked path refused as attachments-only", grant: plan, edit: "secrets/key", want: attach, reject: []string{"is a locked path"}},
		{name: "inline interpreter refused", grant: plan, bash: `python3 -c 'print(1)'`, want: []string{"st-plan"}},
		{name: "temp dir allowed", grant: plan, edit: filepath.Join(temp, "plan.md"), allow: true},
		{name: "shell write to temp allowed", grant: plan, bash: "cat > " + filepath.Join(temp, "plan.md"), allow: true},
		{name: "attach command allowed", grant: plan, bash: "satelle story attach sto_1 --name plan --file - --session s-1 < " + filepath.Join(temp, "plan.md"), allow: true},
		{name: "two seats at one tree still refused", grant: both, edit: "main.go", want: attach},
		{name: "unread scope refused", grant: unread, edit: "main.go", want: []string{"st-plan", "cannot be read", "syntax error", "produces an attachment"}},
		{name: "unread seats refused", grant: Grant{AttachOnly: true, Unread: "ledger locked"}, edit: ".satelle/satelle.toml", want: []string{"cannot be read", "ledger locked", "produces an attachment"}},
		{name: "tree seat allows", grant: Grant{Tree: true}, edit: "main.go", allow: true},
		{name: "tree seat locked reason", grant: Grant{Tree: true}, edit: "secrets/key", want: []string{"is a locked path"}},
		{name: "no seat exempt allowed", edit: "docs/a/b.txt", allow: true},
		{name: "no seat edit refused", edit: "main.go", want: []string{"performer may change the tree", "`satelle story seat <id> --session <session>`"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			grant = c.grant
			var v Verdict
			if c.bash != "" {
				v = g.Bash(c.bash, root)
			} else {
				v = g.Edit(c.edit)
			}
			if v.Allow != c.allow {
				t.Fatalf("allow = %v, want %v (%s)", v.Allow, c.allow, v.Reason)
			}
			if v.Allow {
				return
			}
			if v.AttachOnly != c.grant.AttachOnly {
				t.Errorf("AttachOnly = %v, want %v", v.AttachOnly, c.grant.AttachOnly)
			}
			for _, w := range c.want {
				if !strings.Contains(v.Reason, w) {
					t.Errorf("reason does not contain %q: %s", w, v.Reason)
				}
			}
			for _, w := range c.reject {
				if strings.Contains(v.Reason, w) {
					t.Errorf("reason contains %q: %s", w, v.Reason)
				}
			}
		})
	}
}

func TestGateChmodModeOperand(t *testing.T) {
	root := newRepo(t)
	g := Gate{Root: root, TempRoots: []string{"/tmp"}, Grant: func(string) Grant { return Grant{} }}
	for _, cmd := range []string{"chmod +x /tmp/x.sh", "chmod u+w /tmp/x.sh", "chmod 755 /tmp/x.sh", "chmod a=r /tmp/x.sh"} {
		if v := g.Bash(cmd, root); !v.Allow {
			t.Errorf("%q: denied (%s), want allowed", cmd, v.Reason)
		}
	}
	for _, cmd := range []string{"chmod +x sub/run.sh", "chmod 755 sub/run.sh"} {
		v := g.Bash(cmd, root)
		if v.Allow {
			t.Fatalf("%q: allowed, want refused", cmd)
		}
		if v.Path != filepath.Join(root, "sub/run.sh") {
			t.Errorf("%q: refused path %q, want %q", cmd, v.Path, filepath.Join(root, "sub/run.sh"))
		}
		if !strings.Contains(v.Reason, "edit to sub/run.sh blocked") || strings.Contains(v.Reason, "+x") {
			t.Errorf("%q: reason does not name the file alone: %q", cmd, v.Reason)
		}
	}
	if v := g.Bash("chmod /tmp/x.sh +x", root); v.Allow || v.Path != filepath.Join(root, "+x") {
		t.Errorf("chmod /tmp/x.sh +x: allow %v path %q, want refused at %q", v.Allow, v.Path, filepath.Join(root, "+x"))
	}
}

func TestGateGitDirQuoted(t *testing.T) {
	root := newRepo(t)
	g := Gate{Root: root, TempRoots: []string{}, Grant: func(string) Grant { return Grant{} }}
	for _, verb := range []string{"log --oneline -1", "status", "diff"} {
		if v := g.Bash("git -C "+filepath.ToSlash(root)+" "+verb, root); !v.Allow {
			t.Errorf("unquoted %q: denied (%s), want allowed", verb, v.Reason)
		}
		for _, q := range []string{"'", "\""} {
			cmd := "git -C " + q + root + q + " " + verb
			if v := g.Bash(cmd, root); !v.Allow {
				t.Errorf("%q: denied (%s), want allowed", cmd, v.Reason)
			}
		}
	}
	for _, verb := range []string{"commit -m x", "add ."} {
		for _, q := range []string{"'", "\""} {
			cmd := "git -C " + q + root + q + " " + verb
			v := g.Bash(cmd, root)
			if v.Allow {
				t.Fatalf("%q: allowed, want refused", cmd)
			}
			if v.Path != root {
				t.Errorf("%q: refused path %q, want %q", cmd, v.Path, root)
			}
			if !strings.Contains(v.Reason, root) || strings.Contains(v.Reason, "edit to commit blocked") || strings.Contains(v.Reason, "edit to add blocked") {
				t.Errorf("%q: reason does not name the directory: %q", cmd, v.Reason)
			}
		}
	}
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := "git -C '" + sub + "' add ."
	v := g.Bash(cmd, root)
	if v.Allow || v.Path != sub || !strings.Contains(v.Reason, "edit to sub blocked") {
		t.Errorf("%q: allow %v path %q reason %q, want refused at %q naming sub", cmd, v.Allow, v.Path, v.Reason, sub)
	}
	foreign := newRepo(t)
	temp, _ := filepath.EvalSymlinks(t.TempDir())
	seated := Gate{Root: root, TempRoots: []string{temp}, Grant: func(tree string) Grant { return Grant{Tree: tree == root} }}
	cmd = "git -C '" + foreign + "' commit -m x"
	v = seated.Bash(cmd, root)
	if v.Allow || !strings.Contains(v.Reason, "another repository's working tree") || !strings.Contains(v.Reason, foreign) {
		t.Errorf("%q: allow %v reason %q, want refused by the fence naming %q", cmd, v.Allow, v.Reason, foreign)
	}
	cmd = "cd " + filepath.ToSlash(foreign) + " && python3 -c 'print(1)' && git merge x"
	v = seated.Bash(cmd, root)
	if v.Allow || !strings.Contains(v.Reason, "cd rule") {
		t.Errorf("%q: allow %v reason %q, want refused under the cd rule", cmd, v.Allow, v.Reason)
	}
}

func TestParseInputAcrossHarnesses(t *testing.T) {
	claude := ParseInput([]byte(`{"hook_event_name":"PreToolUse","session_id":"s1","cwd":"/r","tool_name":"Edit","tool_input":{"file_path":"/r/a.go"}}`))
	if claude.Session != "s1" || claude.Path != "/r/a.go" || !claude.IsEdit() || claude.IsShell() {
		t.Errorf("claude edit: %+v", claude)
	}
	bash := ParseInput([]byte(`{"session_id":"s1","tool_name":"Bash","tool_input":{"command":"ls"}}`))
	if !bash.IsShell() || bash.Command != "ls" {
		t.Errorf("claude bash: %+v", bash)
	}
	grok := ParseInput([]byte(`{"hookEventName":"PreToolUse","sessionId":"g1","toolName":"search_replace","toolInput":{"filePath":"a.go"}}`))
	if grok.Session != "g1" || grok.Path != "a.go" || !grok.IsEdit() {
		t.Errorf("grok edit: %+v", grok)
	}
	grokShell := ParseInput([]byte(`{"toolName":"run_terminal_command","toolInput":{"command":"rm x"}}`))
	if !grokShell.IsShell() {
		t.Errorf("grok shell: %+v", grokShell)
	}
	if !reflect.DeepEqual(ParseInput([]byte(`not json`)), Input{}) {
		t.Error("unreadable input is not the zero Input")
	}
}

func cursorFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "integration", Cursor, "testdata", "cursor-"+name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseInputCursorFixtures(t *testing.T) {
	start := ParseInput(cursorFixture(t, "sessionstart"))
	if start.Session == "" || start.DetectedHarness != Cursor || start.Event != "sessionStart" || !slices.Equal(start.Roots, []string{"/work/repo"}) || start.Model != "gemini-3.8-flash-high" {
		t.Fatalf("sessionStart: %+v", start)
	}
	write := ParseInput(cursorFixture(t, "pretooluse-write"))
	if !write.IsEdit() || write.IsShell() || write.Path != "/work/repo/ok.txt" || write.Session != start.Session || write.DetectedHarness != Cursor || write.Model != "gemini-3.8-flash" {
		t.Errorf("Write: %+v (session start %q)", write, start.Session)
	}
	del := ParseInput(cursorFixture(t, "pretooluse-delete"))
	if !del.IsEdit() || del.Path != "/work/repo/deny-me-del.txt" || del.Session != start.Session {
		t.Errorf("Delete: %+v", del)
	}
	sh := ParseInput(cursorFixture(t, "pretooluse-shell"))
	if !sh.IsShell() || sh.IsEdit() || sh.Command != "echo deny-me" || sh.Cwd != "" || sh.Session != start.Session {
		t.Errorf("Shell: %+v", sh)
	}
	compat := ParseInput(cursorFixture(t, "claudecompat-pretooluse"))
	if compat.DetectedHarness != Cursor || !compat.IsEdit() {
		t.Errorf("Cursor's run of a .claude/settings.json hook does not mark Cursor: %+v", compat)
	}
	conv := ParseInput([]byte(`{"conversation_id":"c1","cursor_version":"x"}`))
	if conv.Session != "c1" {
		t.Errorf("conversation_id is not the session fallback: %+v", conv)
	}
	if ParseInput([]byte(`{"session_id":"s1","tool_name":"Edit","tool_input":{"file_path":"/a"}}`)).DetectedHarness != "" {
		t.Error("a claude payload reads as Cursor's")
	}
}

func TestParseInputModelAndHarness(t *testing.T) {
	ide := ParseInput([]byte(`{"session_id":"ide-1","cursor_version":"3.28.7","model_id":"claude-4.5-sonnet"}`))
	if ide.Model != "claude-4.5-sonnet" || ide.Harness(Claude) != Cursor {
		t.Errorf("cursor IDE model_id: %+v harness=%q", ide, ide.Harness(Claude))
	}
	camel := ParseInput([]byte(`{"session_id":"c-1","modelId":"gpt-5.4-high"}`))
	if camel.Model != "gpt-5.4-high" || camel.Harness(Grok) != Grok {
		t.Errorf("camel modelId: %+v harness=%q", camel, camel.Harness(Grok))
	}
	both := ParseInput([]byte(`{"session_id":"b-1","model":"primary-m","model_id":"fallback-m","modelId":"camel-m"}`))
	if both.Model != "primary-m" {
		t.Errorf("model precedence: got %q, want primary-m", both.Model)
	}
	claudeNoModel := ParseInput([]byte(`{"hook_event_name":"SessionStart","session_id":"cl-1","cwd":"/work/repo"}`))
	if claudeNoModel.Model != "" || claudeNoModel.Harness(Claude) != Claude {
		t.Errorf("claude without model: %+v harness=%q", claudeNoModel, claudeNoModel.Harness(Claude))
	}
	if got := (Input{DetectedHarness: Cursor}).Harness(Claude); got != Cursor {
		t.Errorf("Cursor payload via claude flag: harness=%q, want %q", got, Cursor)
	}
	if got := (Input{}).Harness(" pi "); got != Pi {
		t.Errorf("trimmed flag: harness=%q, want %q", got, Pi)
	}
}

func TestDenyEnvelopes(t *testing.T) {
	if d := string(Deny(Claude, "no")); !strings.Contains(d, `"permissionDecision":"deny"`) || !strings.Contains(d, `"permissionDecisionReason":"no"`) {
		t.Errorf("claude deny: %s", d)
	}
	if d := string(Deny(Pi, "no")); !strings.Contains(d, `"permissionDecision":"deny"`) {
		t.Errorf("pi deny: %s", d)
	}
	if d := string(Deny(Grok, "no")); d != `{"decision":"deny","reason":"no"}` {
		t.Errorf("grok deny: %s", d)
	}
	if c := string(Context(Claude, EventSessionStart, "hi", "warn")); !strings.Contains(c, `"additionalContext":"hi"`) || !strings.Contains(c, `"systemMessage":"warn"`) {
		t.Errorf("context: %s", c)
	}
	if c := string(Context(Claude, EventSessionStart, "hi", "")); strings.Contains(c, "systemMessage") {
		t.Errorf("claude context with no notice carries a systemMessage: %s", c)
	}
	if c := string(Context(Pi, EventSessionStart, "hi", "warn")); !strings.Contains(c, `"systemMessage":"warn"`) {
		t.Errorf("pi context: %s", c)
	}
	if c := string(Context(Grok, EventSessionStart, "hi", "warn")); c != `{"systemMessage":"hi"}` {
		t.Errorf("grok session-start context: %s", c)
	}
	if c := Context(Grok, EventPrompt, "hi", ""); c != nil {
		t.Errorf("grok prompt context is not nil: %s", c)
	}
	if d := string(Deny(Cursor, "no")); d != `{"permission":"deny","user_message":"no","agent_message":"no"}` {
		t.Errorf("cursor deny: %s", d)
	}
	for _, h := range []string{Claude, Pi, Grok} {
		if StopAnswer(h) != nil {
			t.Errorf("%s has a stop answer", h)
		}
	}
	if c := string(Context(Cursor, EventSessionStart, "hi", "warn")); c != `{"additional_context":"hi"}` {
		t.Errorf("cursor sessionStart context: %s", c)
	}
	if c := string(Context(Cursor, EventPrompt, "hi", "")); c != `{"continue":true}` {
		t.Errorf("cursor beforeSubmitPrompt answer: %s", c)
	}
	if s := string(StopAnswer(Cursor)); s != `{}` {
		t.Errorf("cursor stop answer: %s", s)
	}
}

func TestStopBlockEnvelopes(t *testing.T) {
	for _, h := range []string{Claude, Pi, Grok} {
		if b := string(StopBlock(h, "r")); b != `{"decision":"block","reason":"r"}` {
			t.Errorf("%s stop block: %s", h, b)
		}
	}
	if b := string(StopBlock(Cursor, "r")); b != `{"followup_message":"r"}` {
		t.Errorf("cursor stop block: %s", b)
	}
}

func TestParseInputGrokFixtures(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "integration", Grok, "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	start := ParseInput(read("grok_session_start.json"))
	if start.Session != "grok-session-0001" || start.Event != "SessionStart" || start.Cwd != "/work/repo" || start.Model != "" {
		t.Errorf("grok SessionStart: %+v", start)
	}
	stop := ParseInput(read("grok_stop.json"))
	if stop.Session != "grok-session-0001" || stop.Event != "Stop" || stop.StopReason != TurnEndReason || !stop.TurnEnd() {
		t.Errorf("grok Stop: %+v", stop)
	}
	for reason, want := range map[string]bool{"end_turn": true, "": true, "channel_closed": false, "shutdown": false} {
		in := ParseInput([]byte(`{"hook_event_name":"Stop","sessionId":"s","reason":"` + reason + `"}`))
		if in.TurnEnd() != want {
			t.Errorf("reason %q: TurnEnd %v, want %v", reason, in.TurnEnd(), want)
		}
	}
	if !ParseInput([]byte(`{"hook_event_name":"Stop","session_id":"s"}`)).TurnEnd() {
		t.Error("a Stop with no reason does not end a turn")
	}
}

func TestParseInputAgy(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "integration", Agy, "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const (
		session = "927af7a5-0a83-415e-ade8-04f6bc753737"
		wt      = "/tmp/agy-hooks-probe-a7FdFA/wt"
		model   = "gemini-3.8-flash-low"
	)
	common := func(name string, in Input) {
		t.Helper()
		if in.DetectedHarness != Agy || in.Session != session || in.Model != model || in.Cwd != wt || !slices.Equal(in.Roots, []string{wt}) {
			t.Errorf("%s: %+v", name, in)
		}
	}
	start := ParseInput(read("agy-sessionstart.json"))
	common("SessionStart", start)
	if start.Event != "SessionStart" {
		t.Errorf("SessionStart event: %+v", start)
	}
	for name, path := range map[string]string{"agy-pretooluse-write_file.json": wt + "/b.txt", "agy-pretooluse-edit_file.json": wt + "/a.txt"} {
		in := ParseInput(read(name))
		common(name, in)
		if !in.IsEdit() || in.IsShell() || in.Path != path || in.Event != "PreToolUse" {
			t.Errorf("%s: %+v", name, in)
		}
	}
	sh := ParseInput(read("agy-pretooluse-run_command.json"))
	common("run_command", sh)
	if !sh.IsShell() || sh.IsEdit() || sh.Tool != "run_command" || sh.Command != "echo CMD-OK" {
		t.Errorf("run_command: %+v", sh)
	}
	stop := ParseInput(read("agy-stop.json"))
	common("Stop", stop)
	if stop.StopReason != TurnEndReason || !stop.TurnEnd() {
		t.Errorf("Stop: %+v", stop)
	}
	grok, err := os.ReadFile(filepath.Join("..", "integration", Grok, "testdata", "grok_session_start.json"))
	if err != nil {
		t.Fatal(err)
	}
	if in := ParseInput(grok); in.DetectedHarness == Agy {
		t.Errorf("agy claimed grok's SessionStart: %+v", in)
	}
}

func TestInstallCursorKeepsUserEntriesAndRemoveStripsOurs(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".cursor", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	user := `{"version":1,"hooks":{"sessionStart":[{"command":"./mine.sh"}],"afterFileEdit":[{"command":"fmt.sh"}]}}`
	if err := os.WriteFile(path, []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, _, err := Install(root, Cursor, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	var doc struct {
		Version int `json:"version"`
		Hooks   map[string][]struct {
			Command string `json:"command"`
			Matcher string `json:"matcher"`
		} `json:"hooks"`
	}
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("installed file does not decode: %v\n%s", err, b)
	}
	if doc.Version != 1 {
		t.Errorf("version %d", doc.Version)
	}
	for event, verb := range map[string]string{"preToolUse": VerbGate, "sessionStart": VerbContext, "beforeSubmitPrompt": VerbPrompt, "stop": VerbStopcheck} {
		n := 0
		for _, e := range doc.Hooks[event] {
			if e.Command == Command(verb, Cursor) {
				n++
				if verb == VerbGate && e.Matcher != "Write|Delete|Shell" {
					t.Errorf("preToolUse matcher %q", e.Matcher)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s: %d satelle entries, want 1\n%s", event, n, b)
		}
	}
	if !strings.Contains(string(b), "./mine.sh") || !strings.Contains(string(b), "fmt.sh") {
		t.Fatalf("user entries lost:\n%s", b)
	}
	if !Installed(root, Cursor) || Installed(root, Claude) {
		t.Error("Installed misreports")
	}
	if _, err := os.Stat(filepath.Join(root, ".claude")); !os.IsNotExist(err) {
		t.Error("installing cursor touched .claude")
	}
	if _, err := Remove(root, Cursor); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	var got, want any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(user), &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after remove:\n%s\nwant %s", b, user)
	}
	if Installed(root, Cursor) {
		t.Error("Installed after remove")
	}

	fresh := t.TempDir()
	if _, err := Remove(fresh, Cursor); err != nil {
		t.Errorf("remove with no file: %v", err)
	}
	if _, _, err := Install(fresh, Cursor, nil, nil); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(fresh, ".cursor", "hooks.json"))
	if !strings.Contains(string(b), `"version": 1`) {
		t.Errorf("a new file lacks version 1:\n%s", b)
	}
	if _, _, err := Install(fresh, Claude, nil, nil); err != nil {
		t.Fatal(err)
	}
	if c, _ := os.ReadFile(filepath.Join(fresh, ".cursor", "hooks.json")); string(c) != string(b) {
		t.Error("installing claude touched .cursor/hooks.json")
	}
}

func TestDefersToCursorInstall(t *testing.T) {
	root := t.TempDir()
	at := func() (string, bool) { return root, true }
	fromCursor := Input{DetectedHarness: Cursor}
	if Defers(Claude, fromCursor, at) {
		t.Error("defers with no cursor install")
	}
	if _, _, err := Install(root, Cursor, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !Defers(Claude, fromCursor, at) {
		t.Error("Cursor's call into the claude entries does not defer")
	}
	never := func() (string, bool) {
		t.Error("root resolved for a call that cannot defer")
		return root, true
	}
	if Defers(Cursor, fromCursor, never) || Defers(Claude, Input{}, never) {
		t.Error("cursor's own call, or claude's, defers")
	}
	if Defers(Claude, fromCursor, func() (string, bool) { return root, false }) {
		t.Error("defers when the root is not found")
	}
}

func TestInstallKeepsUserHooksAndRemoveStripsOurs(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	user := `{"model":"x","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"mine.sh"}]}]}}`
	if err := os.WriteFile(path, []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, _, err := Install(root, Claude, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	if strings.Count(s, Command(VerbGate, Claude)) != 1 || !strings.Contains(s, "mine.sh") || !strings.Contains(s, `"model"`) {
		t.Fatalf("installed settings:\n%s", s)
	}
	for _, verb := range []string{VerbContext, VerbPrompt, VerbStopcheck} {
		if !strings.Contains(s, Command(verb, Claude)) {
			t.Errorf("missing %s hook", verb)
		}
	}
	if _, err := Remove(root, Claude); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if strings.Contains(string(b), "satelle hook") || !strings.Contains(string(b), "mine.sh") {
		t.Fatalf("after remove:\n%s", b)
	}

	if _, _, err := Install(root, Pi, nil, nil); err != nil {
		t.Fatal(err)
	}
	pi, _ := os.ReadFile(filepath.Join(root, ".pi", "extensions", "satelle.ts"))
	if !strings.Contains(string(pi), piint.OwnedMarker) || strings.Contains(string(pi), "__SATELLE_") {
		t.Fatalf("pi extension not rendered:\n%s", pi)
	}
	if i, j := strings.Index(string(pi), `pi.on("session_start"`), strings.Index(string(pi), `pi.on("before_agent_start"`); i < 0 || j < i {
		t.Errorf("pi extension handlers not found in order:\n%s", pi)
	} else if h := string(pi)[i:j]; !strings.Contains(h, "noticeOf(") || !strings.Contains(h, "ui?.notify?.(") {
		t.Errorf("pi session_start does not notify the user of the hook's systemMessage:\n%s", h)
	}
	if _, err := Remove(root, Pi); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".pi", "extensions", "satelle.ts")); !os.IsNotExist(err) {
		t.Error("pi extension survived remove")
	}
	if _, _, err := Install(root, Grok, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(root, Grok); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".grok", "hooks", "satelle.json")); !os.IsNotExist(err) {
		t.Error("grok hook file left with nothing in it")
	}
}

func TestGateRefusesOperatorRecord(t *testing.T) {
	root := newRepo(t)
	g := Gate{Root: root, Grant: func(string) Grant { return Grant{Tree: true} }}
	for _, c := range append(append(slices.Clone(operatorRecordCases), operatorRecordCodeCases...), operatorRecordEscapedCases...) {
		if v := g.Bash(c, root); v.Allow || v.Reason != OperatorRecordDenied {
			t.Errorf("%q: %+v", c, v)
		}
	}
	unread := 0
	for _, c := range append(append(slices.Clone(operatorRecordDataCases), notOperatorRecordCases...), operatorRecordStoryTextCases...) {
		v := g.Bash(c, root)
		if ScanBash(c, root, root, nil).Unreadable != "" {
			unread++
			if v.Allow || v.Reason == OperatorRecordDenied || !strings.Contains(v.Reason, "fail-closed rule") {
				t.Errorf("%q: unread line naming git, want the fail-closed refusal: %+v", c, v)
			}
			continue
		}
		if !v.Allow {
			t.Errorf("%q denied: %s", c, v.Reason)
		}
	}
	if unread == 0 {
		t.Error("no data case is an unread line naming git; the fail-closed pin is not exercised")
	}
	brief := listedProseCases[0]
	if v := g.Bash(brief, root); v.Reason != OperatorRecordDenied {
		t.Errorf("%q without data_commands: %+v", brief, v)
	}
	g.DataCommands, g.IsProgram = []string{"hc"}, proseStub
	if v := g.Bash(brief, root); v.Reason == OperatorRecordDenied {
		t.Errorf("%q with hc in data_commands: %+v", brief, v)
	}
}

func TestGateRefusesRequestAnswer(t *testing.T) {
	root := newRepo(t)
	g := Gate{Root: root, Grant: func(string) Grant { return Grant{Tree: true} }}
	for _, c := range append(slices.Clone(requestAnswerCases), requestAnswerCodeCases...) {
		if v := g.Bash(c, root); v.Allow || v.Reason != RequestAnswerDenied {
			t.Errorf("%q: %+v", c, v)
		}
	}
	for _, c := range append(slices.Clone(requestAnswerDataCases), notRequestAnswerCases...) {
		v := g.Bash(c, root)
		if v.Reason == RequestAnswerDenied {
			t.Errorf("%q: refused as the answer verb: %+v", c, v)
			continue
		}
		if ScanBash(c, root, root, nil).Unreadable != "" {
			if v.Allow || !strings.Contains(v.Reason, "fail-closed rule") {
				t.Errorf("%q: unread line naming git, want the fail-closed refusal: %+v", c, v)
			}
			continue
		}
		if !v.Allow {
			t.Errorf("%q denied: %s", c, v.Reason)
		}
	}
	g = Gate{Root: root, Grant: func(string) Grant { return Grant{} }}
	if v := g.Bash(requestAnswerCases[4], root); v.Reason != RequestAnswerDenied {
		t.Errorf("%q under a session with no grant: %+v", requestAnswerCases[4], v)
	}
}

func TestGateRefusesRequestRate(t *testing.T) {
	root := newRepo(t)
	for _, grant := range []Grant{{Tree: true}, {}} {
		g := Gate{Root: root, Grant: func(string) Grant { return grant }}
		for _, c := range append(slices.Clone(requestRateCases), requestRateCodeCases...) {
			if v := g.Bash(c, root); v.Allow || v.Reason != RequestRateDenied {
				t.Errorf("%q under %+v: %+v", c, grant, v)
			}
		}
	}
	g := Gate{Root: root, Grant: func(string) Grant { return Grant{Tree: true} }}
	for _, c := range slices.Concat(requestRateDataCases, notRequestRateCases, notRequestAnswerCases) {
		if v := g.Bash(c, root); v.Reason == RequestRateDenied {
			t.Errorf("%q: refused as the rate verb: %+v", c, v)
		}
	}
}

func TestUnderTemp(t *testing.T) {
	sys := filepath.Join(os.TempDir(), "satelle-under-temp", "repo")
	if !UnderTemp(nil, sys) {
		t.Errorf("%s is under os.TempDir() but UnderTemp says no", sys)
	}
	if !UnderTemp(nil, "/tmp/satelle-under-temp/repo") {
		t.Error("a path under /tmp is not under the temp dir")
	}
	if UnderTemp(nil, "/home/op/work/repo") {
		t.Error("a path outside every temp root is said to be under the temp dir")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(other, "link")
	if err := os.Symlink(inside, link); err != nil {
		t.Fatal(err)
	}
	roots := []string{root}
	if !UnderTemp(roots, inside) || !UnderTemp(roots, filepath.Join(inside, "x")) {
		t.Error("a path inside the given root is not under it")
	}
	if !UnderTemp(roots, link) {
		t.Errorf("a symlink into the given root (%s -> %s) is not under it", link, inside)
	}
	if UnderTemp(roots, other) || UnderTemp(roots, sys) {
		t.Error("UnderTemp with given roots also used the default temp roots")
	}
}

func TestNativePath(t *testing.T) {
	for _, r := range []struct{ in, win string }{
		{"/tmp/x.sh", `\tmp\x.sh`},
		{"C:/r/sub/f", `C:\r\sub\f`},
		{"/c/r/f", `C:\r\f`},
		{"/c", `C:\`},
		{"/cc/r", `\cc\r`},
		{"/w/a.txt", `W:\a.txt`},
	} {
		if got := nativePath(r.in, true); got != r.win {
			t.Errorf("nativePath(%q, true) = %q, want %q", r.in, got, r.win)
		}
		if got := nativePath(r.in, false); got != r.in {
			t.Errorf("nativePath(%q, false) = %q, want it unchanged", r.in, got)
		}
	}
}

func TestGateEmptyTempRootsDoesNotAllowTemp(t *testing.T) {
	root := newRepo(t)
	other := newRepo(t)
	target := filepath.Join(other, "f.txt")
	if !UnderTemp(nil, target) {
		t.Skip("the test repositories are not under the system temp dir")
	}
	if v := (Gate{Root: root}).Edit(target); !v.Allow {
		t.Fatalf("nil TempRoots: a temp path was denied: %s", v.Reason)
	}
	if v := (Gate{Root: root, TempRoots: []string{}}).Edit(target); v.Allow {
		t.Error("empty TempRoots: a temp path in another repository was allowed")
	}
	if UnderTemp([]string{}, target) {
		t.Error("UnderTemp with no roots matched")
	}

	for _, c := range []struct {
		root, target string
		want         bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/bc", false},
		{"/a/b", "/a/b/../c", false},
		{"/a/b", "/a", false},
	} {
		if got := Within(c.root, c.target); got != c.want || got != within(c.root, c.target) {
			t.Errorf("Within(%q, %q) = %v, want %v", c.root, c.target, got, c.want)
		}
	}
}

type gitAfterCdFixture struct {
	root, wt string
}

func newGitAfterCdFixture(t *testing.T) gitAfterCdFixture {
	t.Helper()
	root := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	gittest.Git(t, root, "worktree", "add", "-q", wt)
	wt, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(wt, "sub"), filepath.Join(root, "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return gitAfterCdFixture{root: root, wt: wt}
}

func (f gitAfterCdFixture) expand(cmd string) string {
	rel, _ := filepath.Rel(f.root, f.wt)
	return strings.NewReplacer("<wt>", filepath.ToSlash(f.wt), "<root>", filepath.ToSlash(f.root), "<rel>", filepath.ToSlash(rel)).Replace(cmd)
}

func TestGateGitAfterCd(t *testing.T) {
	f := newGitAfterCdFixture(t)
	g := Gate{Root: f.root, TempRoots: []string{}, Grant: func(tree string) Grant { return Grant{Tree: tree == f.root} }}
	for _, c := range []string{
		"cd <wt> && git merge x",
		"cd <wt>; git merge x",
		"cd <wt> || ls && git merge x",
		"cd <wt> | cat; git merge x",
		"cd <wt> && git reset --hard",
		"cd <wt> && git commit -m x",
		"cd <wt> && git rebase main",
		"cd '<wt>' && git merge x",
		`cd "<wt>" && git merge x`,
		"cd <rel> && git merge x",
		"cd <wt> && git -C sub merge x",
		"cd <wt> && git -Csub merge x",
		"cd <wt> && ls && git merge x",
		"'cd' <wt> && 'git' merge x",
		"cd <wt> && /usr/bin/git merge x",
		"cd <root> && git merge x",
		"cd sub && git commit -m x",
		"cd <root>; git reset --hard",
	} {
		cmd := f.expand(c)
		if v := g.Bash(cmd, f.root); v.Allow || !strings.Contains(v.Reason, "cd rule") {
			t.Errorf("%q: allow %v (%s), want refused under the cd rule", cmd, v.Allow, v.Reason)
		}
	}
	cmd := f.expand("git -C<wt> merge x")
	if v := g.Bash(cmd, f.root); v.Allow || !within(f.wt, v.Path) || !strings.Contains(v.Reason, "local:"+f.wt) {
		t.Errorf("%q: %+v, want refused at a path under %s naming local:%s", cmd, v, f.wt, f.wt)
	}

	done := Gate{Root: f.root, TempRoots: []string{}, Grant: func(tree string) Grant {
		if tree == f.wt {
			return Grant{AttachOnly: true, Item: "sto_112075bb", State: "done"}
		}
		return Grant{Tree: tree == f.root}
	}}
	cmd = f.expand("git -C <wt> merge x")
	if v := done.Bash(cmd, f.root); v.Allow || !v.AttachOnly || !strings.Contains(v.Reason, "local:"+f.wt) || !strings.Contains(v.Reason, "sto_112075bb") {
		t.Errorf("%q at a done item's worktree: %+v, want refused naming local:%s and sto_112075bb", cmd, v, f.wt)
	}

	for _, c := range []string{
		"cd <wt> && git status",
		"cd <wt> && git log --oneline -1",
		"cd <wt> && git diff",
		"cd <wt>; git show HEAD",
		"cd <wt> && git rev-parse HEAD",
		"cd <wt> && git ls-files",
		"cd <wt> && git -C sub status",
		"cd <wt> && git --no-pager log -1",
		"cd <wt> && git diff HEAD~1",
		"cd <wt> && git log --format='%H %s' -3 | head -1",
	} {
		cmd := f.expand(c)
		if v := g.Bash(cmd, f.root); !v.Allow {
			t.Errorf("%q: refused (%s), want allowed: the git only reads", cmd, v.Reason)
		}
	}

	for _, c := range []string{
		"git commit -m x",
		"git merge x",
		"git add . && git commit -m 'fix: x'",
		`git commit -m "it's fixed (scope)"`,
		"git -C <root> commit -m x",
		"git merge x | tail -5",
		"git reset --hard HEAD~1",
		"git commit -m 'line one\nline two'",
		"git add -A && git commit -m x && ls",
	} {
		cmd := f.expand(c)
		if v := g.Bash(cmd, f.root); !v.Allow {
			t.Errorf("%q: refused (%s), want allowed: the session is seated at its own worktree", cmd, v.Reason)
		}
	}
}

func TestGateRefusesUnreadGit(t *testing.T) {
	f := newGitAfterCdFixture(t)
	g := Gate{Root: f.root, TempRoots: []string{}, Grant: func(tree string) Grant { return Grant{Tree: tree == f.root} }}
	const cdForm = "a cd whose target is not one plain literal path"
	for _, c := range []struct{ cmd, want string }{
		{"cd $WT && git merge x", ""},
		{`cd "$WT" && git merge x`, ""},
		{`cd <wt> && git merge "$b"`, ""},
		{`git -C <wt> merge "$(cat msg)"`, ""},
		{"cd <wt> && git merge `cat b`", ""},
		{`cd $WT && git -C "$(pwd)" merge x`, ""},
		{`cd - && git -C "$(pwd)" merge x`, cdForm},
		{"cd <wt> && git\\\n merge x", "a line continuation"},
		{"cd <wt> && git --no-pager\\\n merge x", "a line continuation"},
		{"cd <wt> && git \\\n  merge x", "a line continuation"},
		{"cd <wt> && git >/dev/null merge x", "a redirection"},
		{"cd <wt> && git diff 2>&1 --output=x", "a redirection"},
		{"cd <wt> && git merge x 2>&1", "a redirection"},
		{"cd <wt> && git merge x > log", "a redirection"},
		{"cd <wt> && git merge x # done", "#"},
		{"cd <wt> & git merge x", "a lone &"},
		{"(cd <wt> && git merge x)", "("},
		{"{ cd <wt>; git merge x; }", "{"},
		{"cd <wt>\ngit merge x", "a newline"},
		{"cd <wt>/s* && git merge x", "*"},
		{"cd <wt> && g\\it merge x", `\`},
		{`cd <wt> && git commit -m "fix!"`, "!"},
		{"cd - && git merge x", cdForm},
		{"cd ~/wt && git merge x", "~"},
		{"cd -P <wt> && git merge x", cdForm},
		{"cd <wt> extra && git merge x", cdForm},
		{"X=1 cd <wt> && git merge x", "an assignment"},
		{"X+=1 cd <wt> && git merge x", "an assignment"},
		{"printf -v d %s <wt>; cd <wt> && git merge x", "the builtin or keyword printf"},
		{"cd <wt> && echo hi && git merge x", "the builtin or keyword echo"},
		{"true && cd <wt> && git merge x", "the builtin or keyword true"},
		{"pwd; cd <wt> && git merge x", "the builtin or keyword pwd"},
		{"pushd <wt> && git merge x", "the builtin or keyword pushd"},
		{"builtin cd <wt> && git merge x", "the builtin or keyword builtin"},
		{"command cd <wt> && git merge x", "the builtin or keyword command"},
		{"if cd <wt>; then git merge x; fi", "the builtin or keyword if"},
		{"time git -C <wt> merge x", "the builtin or keyword time"},
		{"cd <wt> && git status 2>&1", ""},
		{"cd $WT && git log -1", ""},
		{"git diff 2>&1 | head", ""},
		{"git -C <wt> commit -m \"$(cat <<'EOF'\nmsg\nEOF\n)\"", ""},
	} {
		cmd := f.expand(c.cmd)
		v := g.Bash(cmd, f.root)
		if v.Allow || !strings.Contains(v.Reason, "fail-closed rule") || !strings.Contains(v.Reason, c.want) {
			t.Errorf("%q: %+v, want refused under the fail-closed rule naming %q", cmd, v, c.want)
		}
		if ScanBash(cmd, f.root, f.root, nil).Unreadable == "" {
			t.Errorf("%q: Unreadable is empty", cmd)
		}
	}

	for _, cmd := range []string{"GITHUB_TOKEN=s3cr3t git push", "X+=s3cr3t git push"} {
		v := g.Bash(cmd, f.root)
		if v.Allow || strings.Contains(v.Reason, "s3cr3t") || !strings.Contains(v.Reason, "an assignment to "+cmd[:strings.IndexAny(cmd, "+=")]) {
			t.Errorf("%q: %+v, want refused naming the variable and never its value", cmd, v)
		}
	}

	temp, _ := filepath.EvalSymlinks(t.TempDir())
	tg := Gate{Root: f.root, TempRoots: []string{temp}, Grant: func(tree string) Grant { return Grant{Tree: tree == f.root} }}
	for _, cmd := range []string{
		"echo done # note",
		"(make test)",
		"ls *.go",
		"cd $D && make test",
		"cat .gitignore > " + filepath.ToSlash(filepath.Join(temp, "x")),
	} {
		if v := tg.Bash(cmd, f.root); !v.Allow {
			t.Errorf("%q: refused (%s), want allowed: an unread line that names no git is judged as before", cmd, v.Reason)
		}
	}
}

func TestCanonicalPath(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	j := func(p ...string) string { return filepath.Join(append([]string{d}, p...)...) }
	for _, dir := range []string{j("T"), j("R", "sub")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(j("R", "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][2]string{
		{j("R", "f"), j("T", "flink")},
		{j("R", "sub"), j("T", "sublink")},
		{j("R", "absent"), j("T", "dangling")},
		{"../new2.go", j("R", "sub", "dl")},
		{j("T", "loop2"), j("T", "loop1")},
		{j("T", "loop1"), j("T", "loop2")},
	} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
	}
	sep := string(filepath.Separator)
	for _, r := range []struct{ in, canonical, entry string }{
		{j("T", "flink"), j("R", "f"), j("T", "flink")},
		{j("T", "sublink", "new", "x"), j("R", "sub", "new", "x"), j("R", "sub", "new", "x")},
		{j("T", "dangling"), j("R", "absent"), j("T", "dangling")},
		{j("T", "sublink", "dl"), j("R", "new2.go"), j("R", "sub", "dl")},
		{j("T", "sublink") + sep + ".." + sep + "x", j("R", "x"), j("R", "x")},
		{j("T", "missing") + sep + ".." + sep + "x", j("T", "x"), j("T", "x")},
		{j("T", "missing") + sep + ".." + sep + "flink", j("R", "f"), j("T", "flink")},
		{j("T", "missing") + sep + ".." + sep + "sublink" + sep + "x", j("R", "sub", "x"), j("R", "sub", "x")},
		{j("T", "missing", "deeper") + sep + ".." + sep + ".." + sep + "sublink", j("R", "sub"), j("T", "sublink")},
		{j("T", "loop1", "x"), j("T", "loop1", "x"), j("T", "loop1", "x")},
		{j("T") + sep + "." + sep + "plain", j("T", "plain"), j("T", "plain")},
	} {
		if got := CanonicalPath(r.in); got != r.canonical {
			t.Errorf("CanonicalPath(%s) = %s, want %s", r.in, got, r.canonical)
		}
		if got := EntryPath(r.in); got != r.entry {
			t.Errorf("EntryPath(%s) = %s, want %s", r.in, got, r.entry)
		}
	}
	for _, r := range []struct{ p, want string }{
		{"$TMPDIR/x", d + sep + "$TMPDIR/x"},
		{"~/x", d + sep + "~/x"},
		{"a/../b", d + sep + "a/../b"},
		{j("abs"), j("abs")},
	} {
		if got := JoinLiteral(d, r.p); got != r.want {
			t.Errorf("JoinLiteral(%s, %s) = %s, want %s", d, r.p, got, r.want)
		}
	}
}

func TestEditGateAliasedRootMatchesItsCanonicalTree(t *testing.T) {
	p, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(p, "private", "var", "r")
	other := filepath.Join(p, "private", "var", "o")
	for _, d := range []string{filepath.Join(real, ".git"), filepath.Join(other, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(p, "var")
	if err := os.Symlink(filepath.Join(p, "private", "var"), alias); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	g := Gate{Root: real, TempRoots: []string{}, Grant: func(tree string) Grant { return Grant{Tree: tree == real} }}
	for _, c := range []struct {
		name string
		v    Verdict
	}{
		{"edit through the alias", g.Edit(filepath.Join(alias, "r", "f.go"))},
		{"edit at the canonical path", g.Edit(filepath.Join(real, "f.go"))},
		{"shell write through the alias", g.Bash("echo x > "+filepath.Join(alias, "r", "f.go"), real)},
	} {
		if !c.v.Allow {
			t.Errorf("%s: refused: %s", c.name, c.v.Reason)
		}
	}
	for _, c := range []struct {
		name string
		v    Verdict
	}{
		{"edit of another repo through the alias", g.Edit(filepath.Join(alias, "o", "f.go"))},
		{"shell write to another repo through the alias", g.Bash("echo x > "+filepath.Join(alias, "o", "f.go"), real)},
	} {
		if c.v.Allow || !strings.Contains(c.v.Reason, other) {
			t.Errorf("%s: want refusal naming %s, got %+v", c.name, other, c.v)
		}
	}
}

func TestGateRefusesTheUnresolvedCloseInAnAgentSession(t *testing.T) {
	root := newRepo(t)
	refused := []string{
		"satelle story set sto_x --status cancelled --reason gone",
		"bash -c 'satelle task set tas_x --status cancelled --reason=gone'",
		"env -u SATELLE_SESSION satelle story set sto_x --reason gone --status cancelled",
		"SATELLE_SESSION= satelle story set sto_x --status cancelled --json --reason gone",
		"env -u SATELLE_SESSION satelle task set tas_x --status cancelled --json --reason=gone",
		"satelle story --json set sto_x --status cancelled --reason gone",
		"env -u SATELLE_SESSION satelle story --reason=gone set sto_x --status cancelled",
		"SATELLE_SESSION= satelle --reason gone story set sto_x --status cancelled",
		"bash -c 'satelle --reason=gone task set tas_x --status cancelled'",
	}
	allowed := []string{
		"satelle story set sto_x --status review",
		"echo 'satelle story set x --reason y'",
		"satelle request rate req_1 --risk low --json",
	}
	for _, grant := range []Grant{{Tree: true}, {}} {
		g := Gate{Root: root, Grant: func(string) Grant { return grant }}
		for _, c := range refused {
			if v := g.Bash(c, root); v.Allow || v.Reason != UnresolvedCloseDenied {
				t.Errorf("%q under %+v: %+v", c, grant, v)
			}
		}
	}
	if !strings.Contains(UnresolvedCloseDenied, "a person moves an item whose workflow does not resolve") {
		t.Errorf("the refusal does not say who moves the item: %s", UnresolvedCloseDenied)
	}
	g := Gate{Root: root, Grant: func(string) Grant { return Grant{Tree: true} }}
	for _, c := range allowed {
		if v := g.Bash(c, root); v.Reason == UnresolvedCloseDenied {
			t.Errorf("%q: refused as the unresolved close: %+v", c, v)
		}
	}
}

func TestGateRefusesTheAnswerCall(t *testing.T) {
	root := newRepo(t)
	g := Gate{Root: root, Grant: func(string) Grant { return Grant{Tree: true} }}
	var lines []string
	for _, p := range answerCallParity {
		lines = append(lines, p.call, p.key)
	}
	lines = slices.Concat(lines, answerCallParityExtras, answerCallCases, answerKeyCases)
	for _, c := range lines {
		if v := g.Bash(c, root); v.Allow || v.Reason != RequestAnswerDenied {
			t.Errorf("%q: %+v", c, v)
		}
	}
	f := newAnswerKeyHome(t)
	gh := Gate{Root: f.repo, Grant: func(string) Grant { return Grant{Tree: true} }, Protected: []string{f.key}, Home: f.home}
	for _, c := range slices.Concat(f.refused, f.syntax) {
		if v := gh.Bash(c, f.repo); v.Allow || v.Reason != RequestAnswerDenied {
			t.Errorf("%q: %+v", c, v)
		}
	}
	for _, name := range []string{"satelle.local.v1.AnswerService", "answer-key"} {
		if !strings.Contains(RequestAnswerDenied, name) {
			t.Errorf("RequestAnswerDenied does not name %s", name)
		}
	}
}

func TestGateSearchRefusesRootsOverTheKey(t *testing.T) {
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h, ".satelle")
	key := filepath.Join(dir, "answer-key")
	for _, d := range []string{filepath.Join(dir, "sub"), filepath.Join(h, "work", "repo"), filepath.Join(h, ".satelle2")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(key, []byte("k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g := Gate{Protected: []string{key}, Home: h}
	repo := filepath.Join(h, "work", "repo")
	volume := filepath.VolumeName(h) + string(filepath.Separator)
	refused := []struct{ root, cwd string }{
		{key, repo}, {dir, repo}, {h, repo}, {volume, repo},
		{"~", repo}, {"~/.satelle", repo}, {"~/.satelle/answer-key", repo},
		{"", h},
		{"..", filepath.Join(dir, "sub")},
		{"~other", repo},
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(h, "work", "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		refused = append(refused, struct{ root, cwd string }{link, repo})
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		refused = append(refused, struct{ root, cwd string }{filepath.Join(h, ".SATELLE"), repo})
	}
	for _, c := range refused {
		if v := g.Search(c.root, c.cwd); v.Allow || v.Reason != fmt.Sprintf(ProtectedSearchDenied, orCwd(c.root, c.cwd)) {
			t.Errorf("Search(%q, %q) = %+v, want refused", c.root, c.cwd, v)
		}
	}
	if v := (Gate{Protected: []string{key}}).Search("~", repo); v.Allow {
		t.Errorf("~ with no home allowed: %+v", v)
	}
	for _, c := range []struct{ root, cwd string }{
		{repo, repo}, {"", repo}, {filepath.Join(h, ".satelle2"), repo}, {filepath.Join(os.TempDir(), "x"), repo},
	} {
		if v := g.Search(c.root, c.cwd); !v.Allow {
			t.Errorf("Search(%q, %q) refused: %s", c.root, c.cwd, v.Reason)
		}
	}
}

func orCwd(root, cwd string) string {
	if strings.TrimSpace(root) == "" {
		return cwd
	}
	return root
}

func TestParseInputSearchTools(t *testing.T) {
	for _, tool := range []string{"Grep", "Glob"} {
		raw, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse", "session_id": "s1", "tool_name": tool,
			"tool_input": map[string]string{"pattern": "x", "path": "/r"},
		})
		in := ParseInput(raw)
		if !in.IsSearch() || in.IsEdit() || in.IsShell() || in.Path != "/r" {
			t.Errorf("%s: %+v search=%v edit=%v shell=%v", tool, in, in.IsSearch(), in.IsEdit(), in.IsShell())
		}
	}
	edit := ParseInput([]byte(`{"hook_event_name":"PreToolUse","tool_name":"Edit","tool_input":{"file_path":"/r/a.go"}}`))
	if !edit.IsEdit() || edit.IsSearch() || edit.IsShell() {
		t.Errorf("Edit: %+v", edit)
	}
	bash := ParseInput([]byte(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`))
	if !bash.IsShell() || bash.IsSearch() || bash.IsEdit() {
		t.Errorf("Bash: %+v", bash)
	}
}
