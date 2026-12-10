package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCodemodeRefusedOffPi(t *testing.T) {
	grant := []string{"Read", "Grep", "Glob", "Codemode"}
	for _, adapter := range []string{"claude", "grok", "cursor-agent", "agy", "session"} {
		c := Catalog{"x": {Name: "x", Command: adapter, Model: "m", Tools: grant}}
		errs := c.Validate()
		want := adapter + ` adapter cannot express tool "Codemode"`
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "agents.x") || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%s: %v, want one error naming %q", adapter, errs, want)
		}
	}
	c := Catalog{"x": {Name: "x", Command: "pi", Model: "m", Tools: grant}}
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("a pi codemode judge: %v", errs)
	}
	if err := CheckJudge(c["x"]); err != nil {
		t.Fatalf("a pi codemode judge may judge: %v", err)
	}
	if err := CheckJudge(Binding{Name: "w", Command: "pi", Tools: []string{"Read", "Edit", "Codemode"}}); err == nil || !strings.Contains(err.Error(), "Read Grep Glob Codemode") {
		t.Fatalf("an Edit-granted pi codemode binding: %v", err)
	}
	if !IsReadOnly(grant) {
		t.Fatal("Read, Grep, Glob and Codemode is not read-only")
	}
}

func TestCatalogAndGrants(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "agents.toml")
	os.WriteFile(p, []byte(`
[agents.r]
command = "claude"
model = "m1"
tools = ["Read", "Grep", "Glob"]
[agents.w]
command = "/opt/bin/claude --foo"
tools = ["Read", "Edit", "Bash(go test:*)"]
placement = "remote:n1"
[agents.me]
command = "session"
`), 0o644)
	c, err := LoadCatalog(p)
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Validate(); len(errs) > 0 {
		t.Fatal(errs)
	}
	if c["r"].Name != "r" || !c.Has("w") || strings.Join(c.Names(), ",") != "me,r,w" {
		t.Fatalf("catalog %+v", c)
	}
	if !IsReadOnly(c["r"].Tools) || IsReadOnly(c["w"].Tools) || !IsReadOnly(nil) {
		t.Fatal("IsReadOnly")
	}
	if err := CheckJudge(c["r"]); err != nil {
		t.Fatal(err)
	}
	if err := CheckJudge(c["w"]); err == nil {
		t.Fatal("writer may judge")
	}
	if err := CheckJudge(c["me"]); err == nil {
		t.Fatal("session may judge")
	}
	if !IsSession(c["me"]) || IsSession(c["r"]) {
		t.Fatal("IsSession")
	}

	os.WriteFile(p, []byte("[agents.x]\ncommand = \"claude\"\ncolour = 1\n"), 0o644)
	if _, err := LoadCatalog(p); err == nil || !strings.Contains(err.Error(), "agents.x.colour") {
		t.Fatalf("strict: %v", err)
	}
	os.WriteFile(p, []byte("[agents.x]\ncommand = \"claude\"\ndenies = [\"Write\"]\n"), 0o644)
	if _, err := LoadCatalog(p); err == nil || !strings.Contains(err.Error(), "agents.x.denies") {
		t.Fatalf("misspelt deny: %v", err)
	}
	bad := Catalog{"x": {Name: "x", Command: "aider", Tools: []string{"Delete"}, Placement: "moon"}}
	if errs := bad.Validate(); len(errs) != 3 {
		t.Fatalf("want 3 problems, got %v", errs)
	}
	good := Catalog{"c": {Name: "c", Command: "cursor-agent", Model: "m", Tools: []string{"Read", "Grep", "Glob"}}}
	if errs := good.Validate(); len(errs) != 0 {
		t.Fatalf("a read-only cursor-agent binding: %v", errs)
	}
	if err := CheckJudge(good["c"]); err != nil {
		t.Fatalf("a read-only cursor-agent binding may judge: %v", err)
	}
	if err := CheckJudge(Binding{Name: "e", Command: "cursor-agent", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write"}}); err == nil {
		t.Fatal("an Edit-granted cursor-agent binding may judge")
	}
	shell := Catalog{"cs": {Name: "cs", Command: "cursor-agent", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}}}
	if errs := shell.Validate(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "agents.cs") || !strings.Contains(errs[0].Error(), "grant no Bash") {
		t.Fatalf("a Bash-granted cursor-agent binding: %v", errs)
	}
	piShell := Catalog{"pc": {Name: "pc", Command: "pi", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}}}
	if errs := piShell.Validate(); len(errs) != 0 {
		t.Fatalf("a Bash-granted pi binding: %v", errs)
	}
	if a, err := AdapterFor(Binding{Command: "/opt/x/cursor-agent"}); err != nil || a.Name() != "cursor-agent" {
		t.Fatalf("AdapterFor(/opt/x/cursor-agent) = %v, %v", a, err)
	}
	agyJudge := Catalog{"a": {Name: "a", Command: "agy", Model: "gemini-4-hydrogen", Effort: "high", Tools: []string{"Read", "Grep", "Glob"}}}
	if errs := agyJudge.Validate(); len(errs) != 0 {
		t.Fatalf("a read-only agy binding: %v", errs)
	}
	if err := CheckJudge(agyJudge["a"]); err != nil {
		t.Fatalf("a read-only agy binding may judge: %v", err)
	}
	if err := CheckJudge(Binding{Name: "e", Command: "agy", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write"}}); err == nil {
		t.Fatal("an Edit-granted agy binding may judge")
	}
	agyShell := Catalog{"as": {Name: "as", Command: "agy", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}}}
	if errs := agyShell.Validate(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "agents.as") || !strings.Contains(errs[0].Error(), "grant no Bash") {
		t.Fatalf("a Bash-granted agy binding: %v", errs)
	}
	if a, err := AdapterFor(Binding{Command: "/opt/x/agy"}); err != nil || a.Name() != "agy" {
		t.Fatalf("AdapterFor(/opt/x/agy) = %v, %v", a, err)
	}
}

func argvOf(t *testing.T, req Request) ([]string, error) {
	t.Helper()
	a, err := AdapterFor(req.Binding)
	if err != nil {
		t.Fatal(err)
	}
	return a.Argv(req)
}

func withCommand(req Request, command string) Request {
	req.Binding.Command = command
	return req
}

func TestArgvExpressesGrantsAndDenies(t *testing.T) {
	performer := Request{Binding: Binding{Name: "p", Command: "claude --x", Model: "m", Tools: []string{"Read", "Bash(go test:*)"}, Deny: []string{"Write"}}, Deny: PerformerDenies, System: "sys"}
	argv, err := argvOf(t, performer)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(argv, " ")
	for _, want := range []string{"claude --x -p --output-format json", "--model m", "--tools Read,Bash", "--allowedTools Read,Bash(go test:*)", "--disallowedTools Write,Bash(satelle story set:*)", "--append-system-prompt sys"} {
		if !strings.Contains(got, want) {
			t.Fatalf("claude argv lacks %q: %s", want, got)
		}
	}
	if _, err := argvOf(t, withCommand(performer, "grok")); err == nil {
		t.Fatal("grok expressed a scoped deny")
	}
	if _, err := argvOf(t, withCommand(performer, "pi")); err == nil || !strings.Contains(err.Error(), `cannot express tool "Bash(go test:*)"`) || strings.Contains(err.Error(), "scoped deny") {
		t.Fatalf("pi on a scoped grant: %v, want the scoped grant refused and the performer denies expressed", err)
	}
	argv, err = argvOf(t, Request{Binding: Binding{Command: "pi", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}}, Deny: PerformerDenies})
	if err != nil {
		t.Fatalf("pi shell performer: %v", err)
	}
	if got := strings.Join(argv, " "); !strings.Contains(got, "--extension satelle-pi-guard.ts") || !strings.Contains(got, "--tools read,grep,find,ls,edit,write,bash") {
		t.Fatalf("pi shell performer argv %s", got)
	}
	editor := Request{Binding: Binding{Command: "pi", Tools: []string{"Read", "Edit", "Glob"}, Deny: []string{"Edit"}}, Deny: PerformerDenies}
	argv, err = argvOf(t, editor)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argv, " "); !strings.Contains(got, "--tools read,find,ls") || !strings.Contains(got, "--no-session") {
		t.Fatalf("pi argv %s", got)
	}
	argv, err = argvOf(t, Request{Binding: Binding{Command: "cursor-agent", Model: "m", Tools: []string{"Read", "Grep", "Glob"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argv, " "); !strings.Contains(got, "cursor-agent -p --output-format stream-json --trust --model m --mode ask") || strings.Contains(got, "--force") {
		t.Fatalf("cursor judge argv %s", got)
	}
	writer := []string{"Read", "Grep", "Glob", "Edit", "Write"}
	argv, err = argvOf(t, Request{Binding: Binding{Command: "cursor-agent", Tools: writer}, Deny: PerformerDenies})
	if err != nil || !slices.Contains(argv, "--force") || slices.Contains(argv, "--mode") {
		t.Fatalf("cursor performer argv %v %v", argv, err)
	}
	for name, tools := range map[string][]string{
		"Bash with Edit":    {"Read", "Grep", "Glob", "Edit", "Write", "Bash"},
		"Bash without Edit": {"Read", "Grep", "Glob", "Bash"},
		"scoped Bash":       {"Read", "Grep", "Glob", "Edit", "Write", "Bash(go test:*)"},
	} {
		if _, err := argvOf(t, Request{Binding: Binding{Command: "cursor-agent", Tools: tools}, Deny: PerformerDenies}); err == nil || !strings.Contains(err.Error(), "grant no Bash") {
			t.Errorf("cursor %s: %v", name, err)
		}
	}
	for name, b := range map[string]Binding{
		"only Edit":    {Command: "cursor-agent", Tools: []string{"Read", "Grep", "Glob", "Edit"}},
		"missing Glob": {Command: "cursor-agent", Tools: []string{"Read", "Grep"}},
		"NotebookEdit": {Command: "cursor-agent", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "NotebookEdit"}},
		"effort":       {Command: "cursor-agent", Tools: []string{"Read", "Grep", "Glob"}, Effort: "high"},
	} {
		if _, err := argvOf(t, Request{Binding: b}); err == nil {
			t.Errorf("cursor expressed %s", name)
		}
	}
	argv, err = argvOf(t, Request{Binding: Binding{Command: "agy", Model: "gemini-4-hydrogen", Effort: "high", Tools: []string{"Read", "Grep", "Glob"}}, Prompt: "do", System: "sys"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argv, " "); got != "agy --input-format stream-json --output-format stream-json --disable-slash-commands --settings <settings file> --add-dir <run dir> --add-dir <guard dir> --model gemini-4-hydrogen --effort high" {
		t.Fatalf("agy judge argv %s", got)
	}
	if _, err := argvOf(t, Request{Binding: Binding{Command: "agy", Tools: writer}, Deny: PerformerDenies}); err != nil {
		t.Fatalf("agy performer: %v", err)
	}
	for name, b := range map[string]Binding{
		"Bash":              {Command: "agy", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}},
		"Bash without Edit": {Command: "agy", Tools: []string{"Read", "Grep", "Glob", "Bash"}},
		"scoped Bash":       {Command: "agy", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash(go test:*)"}},
		"NotebookEdit":      {Command: "agy", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "NotebookEdit"}},
		"only Edit":         {Command: "agy", Tools: []string{"Read", "Grep", "Glob", "Edit"}},
		"missing Glob":      {Command: "agy", Tools: []string{"Read", "Grep"}},
		"unknown effort":    {Command: "agy", Tools: []string{"Read", "Grep", "Glob"}, Effort: "extreme"},
		"effort twice":      {Command: "agy", Tools: []string{"Read", "Grep", "Glob"}, Model: "gemini-4-hydrogen-high", Effort: "low"},
	} {
		_, err := argvOf(t, Request{Binding: b, Deny: PerformerDenies})
		if err == nil || (strings.HasPrefix(name, "Bash") || name == "scoped Bash") && !strings.Contains(err.Error(), "grant no Bash") {
			t.Errorf("agy %s: %v", name, err)
		}
	}
	argv, err = argvOf(t, Request{Binding: Binding{Command: "grok", Tools: []string{"Read", "Grep"}, Deny: []string{"Write"}}, Prompt: "do"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argv, " "); !strings.Contains(got, "--prompt-file <prompt file>") || strings.Contains(got, " do ") || !strings.Contains(got, "--tools read_file,grep") || !strings.Contains(got, "--deny write_file") {
		t.Fatalf("grok argv %s", got)
	}
}

func TestNoAdapterPutsThePromptInArgv(t *testing.T) {
	const prompt = "UNIQUE-PROMPT-TEXT"
	for _, cmd := range []string{"claude", "pi", "grok", "cursor-agent", "agy"} {
		argv, err := argvOf(t, Request{Binding: Binding{Command: cmd, Tools: []string{"Read", "Grep", "Glob"}}, Prompt: prompt, System: "skill"})
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		if strings.Contains(strings.Join(argv, "\x00"), prompt) {
			t.Errorf("%s puts the prompt in argv: %q", cmd, argv)
		}
	}
}

func TestCatalogDecodesBrief(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "agents.toml")
	if err := os.WriteFile(p, []byte(`
[agents.single]
command = "claude"
model = "m1"
tools = ["Read", "Grep", "Glob"]
brief = "Read only the diff and files it touches."
[agents.multi]
command = "cursor-agent"
model = "m2"
tools = ["Read", "Grep", "Glob"]
brief = """
Read the changed files first.
Do not explore unrelated packages.
"""
[agents.plain]
command = "claude"
model = "m3"
tools = ["Read", "Grep", "Glob"]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCatalog(p)
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Validate(); len(errs) > 0 {
		t.Fatalf("Validate: %v", errs)
	}
	for _, name := range []string{"single", "multi", "plain"} {
		if err := CheckJudge(c[name]); err != nil {
			t.Fatalf("CheckJudge(%s): %v", name, err)
		}
	}
	if got := c["single"].Brief; got != "Read only the diff and files it touches." {
		t.Errorf("single brief = %q", got)
	}
	if got := c["multi"].Brief; got != "Read the changed files first.\nDo not explore unrelated packages.\n" {
		t.Errorf("multi brief = %q", got)
	}
	if got := c["plain"].Brief; got != "" {
		t.Errorf("plain brief = %q, want empty", got)
	}
}

func TestFallbackProblems(t *testing.T) {
	judge := func(name, fallback string) Binding {
		return Binding{Name: name, Command: "claude", Tools: []string{"Read"}, Fallback: fallback}
	}
	c := Catalog{
		"ok":      judge("ok", "plain"),
		"plain":   judge("plain", ""),
		"ghosted": judge("ghosted", "ghost"),
		"selfish": judge("selfish", "selfish"),
		"chained": judge("chained", "ok"),
	}
	for name, want := range map[string]string{
		"ok":      "",
		"plain":   "",
		"ghosted": `fallback "ghost" is not in the agents catalog`,
		"selfish": "fallback names the agent itself",
		"chained": `fallback "ok" names its own fallback "plain"; a fallback is one level`,
	} {
		errs := c.FallbackProblems(name)
		if want == "" {
			if len(errs) != 0 {
				t.Errorf("%s: %v", name, errs)
			}
			continue
		}
		if len(errs) != 1 || errs[0].Error() != want {
			t.Errorf("%s: %v, want %q", name, errs, want)
		}
	}
	var all []string
	for _, err := range c.Validate() {
		all = append(all, err.Error())
	}
	joined := strings.Join(all, "\n")
	for _, w := range []string{`agents.ghosted: fallback "ghost"`, "agents.selfish: fallback", `agents.chained: fallback "ok"`} {
		if !strings.Contains(joined, w) {
			t.Errorf("Validate lacks %q:\n%s", w, joined)
		}
	}

	dir := t.TempDir()
	p := filepath.Join(dir, "agents.toml")
	os.WriteFile(p, []byte("[agents.a]\ncommand = \"claude\"\nfallback = \"b\"\n[agents.b]\ncommand = \"claude\"\n[agents.c]\ncommand = \"claude\"\n"), 0o644)
	tracked, err := LoadCatalog(p)
	if err != nil || tracked["a"].Fallback != "b" {
		t.Fatalf("decode: %v %+v", err, tracked["a"])
	}
	local := filepath.Join(dir, "agents.local.toml")
	os.WriteFile(local, []byte("[agents.a]\nfallback = \"c\"\n"), 0o644)
	merged, ovs, err := tracked.Override(local)
	if err != nil || merged["a"].Fallback != "c" || len(ovs) != 1 || !slices.Equal(ovs[0].Fields, []string{"fallback"}) {
		t.Fatalf("override: %v %+v %+v", err, merged["a"], ovs)
	}
}

func TestCatalogOverlay(t *testing.T) {
	shared := Catalog{
		"a": {Name: "a", Model: "shared-a", Fallback: "b"},
		"b": {Name: "b", Model: "shared-b"},
	}
	same := func(x, y Catalog) bool { return reflect.ValueOf(x).Pointer() == reflect.ValueOf(y).Pointer() }
	if !same(shared.Overlay(nil), shared) || !same(shared.Overlay(Catalog{}), shared) {
		t.Error("an empty overlay is not the receiver")
	}
	got := shared.Overlay(Catalog{"a": {Name: "a", Model: "part-a"}, "c": {Name: "c", Model: "part-c"}})
	want := Catalog{
		"a": {Name: "a", Model: "part-a"},
		"b": {Name: "b", Model: "shared-b"},
		"c": {Name: "c", Model: "part-c"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("overlay = %+v, want %+v", got, want)
	}
	if got["a"].Fallback != "" {
		t.Errorf("a part binding kept the shared fallback %q", got["a"].Fallback)
	}
	if shared["a"].Model != "shared-a" || shared["a"].Fallback != "b" || len(shared) != 2 {
		t.Errorf("the receiver changed: %+v", shared)
	}
}

func TestParseCatalogMatchesLoadCatalog(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{
		"[agents.r]\ncommand = \"claude\"\nmodel = \"m\"\ntools = [\"Read\"]\nfallback = \"s\"\n[agents.s]\ncommand = \"grok\"\n",
		"[agents.r]\ncommand = \"claude\"\nbogus = 1\n",
		"",
	} {
		p := filepath.Join(dir, "agents.toml")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		loaded, lerr := LoadCatalog(p)
		parsed, perr := ParseCatalog(p, []byte(body))
		if !reflect.DeepEqual(loaded, parsed) || fmt.Sprint(lerr) != fmt.Sprint(perr) {
			t.Errorf("body %q: load %+v %v, parse %+v %v", body, loaded, lerr, parsed, perr)
		}
		if body == "" && (lerr != nil || len(loaded) != 0) {
			t.Errorf("an empty file: %+v %v", loaded, lerr)
		}
		if strings.Contains(body, "bogus") && (perr == nil || !strings.Contains(perr.Error(), "unknown key")) {
			t.Errorf("unknown key: %v", perr)
		}
	}
}
