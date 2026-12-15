package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

func boundControl(t *testing.T) *fakeserver.Server {
	t.Helper()
	repoControl(t, "", "s-1")
	t.Setenv("SATELLE_TOKEN", testToken)
	srv := fakeserver.Start(t, testToken)
	must(t, "project", "create", "acme", "--bind", "--server", srv.URL)
	return srv
}

func registerRepo(t *testing.T, name, origin string) {
	t.Helper()
	must(t, "repo", "add", name, "--origin", origin, "--path", checkoutWith(t, origin), "--session", "s-1")
}

func notBound(repos []doctorIssue) []doctorIssue {
	var out []doctorIssue
	for _, is := range repos {
		if strings.Contains(is.Problem, "not bound to") {
			out = append(out, is)
		}
	}
	return out
}

func hasNote(rep doctorReport, sub string) bool {
	return slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, sub) })
}

func getProjectCalls(srv *fakeserver.Server) int {
	n := 0
	for _, c := range srv.Calls() {
		if strings.Contains(c.Method, "GetProject") {
			n++
		}
	}
	return n
}

func TestDoctorReportsRegisteredRepoTheProjectIsNotBoundTo(t *testing.T) {
	srv := boundControl(t)
	srv.BindGitHub("acme", "o/r")
	srv.BindGitHubVia("acme", "o/s", 2)
	registerRepo(t, "r", "git@github.com:o/r.git")
	registerRepo(t, "s", "https://github.com/o/s")
	registerRepo(t, "x", "https://github.com/o/x")
	repos, _, _, err := doctorRepos(t)
	got := notBound(repos)
	if len(got) != 1 {
		t.Fatalf("not-bound issues %+v, want one", repos)
	}
	p := got[0].Problem
	for _, want := range []string{"x: ", "https://github.com/o/x", "acme", "not bound", "bound: https://github.com/o/r, https://github.com/o/s"} {
		if !strings.Contains(p, want) {
			t.Errorf("problem %q lacks %q", p, want)
		}
	}
	if strings.Contains(p, reporeg.Unparseable) || got[0].Fix == "" {
		t.Errorf("issue %+v", got[0])
	}
	for _, is := range repos {
		if strings.HasPrefix(is.Problem, "r: ") || strings.HasPrefix(is.Problem, "s: ") {
			t.Errorf("a bound repository raised %+v", is)
		}
	}
	if err == nil {
		t.Error("doctor exited 0 with an unbound repository")
	}
}

func TestDoctorNotesRegisteredRepoNotOnGitHub(t *testing.T) {
	const ado = "https://dev.azure.com/org/proj/_git/ado"
	notesFor := func(rep doctorReport, sub string) []string {
		var out []string
		for _, n := range rep.Notes {
			if strings.Contains(n, sub) {
				out = append(out, n)
			}
		}
		return out
	}
	srv := boundControl(t)
	srv.BindGitHub("acme", "o/r")
	registerRepo(t, "r", "https://github.com/o/r")
	registerRepo(t, "x", "https://github.com/o/x")
	registerRepo(t, "ado", ado)
	repos, rep, _, err := doctorRepos(t)
	for _, is := range repos {
		if strings.HasPrefix(is.Problem, "ado: ") {
			t.Errorf("the non-GitHub repository raised %+v", is)
		}
	}
	got := notBound(repos)
	if len(got) != 1 || !strings.HasPrefix(got[0].Problem, "x: ") || !strings.Contains(got[0].Fix, "install the satelle GitHub app on https://github.com/o/x for project acme") {
		t.Errorf("github.com not-bound issues %+v, want one for x", got)
	}
	if err == nil {
		t.Error("doctor exited 0 with an unbound github.com repository")
	}
	notes := notesFor(rep, "ado")
	if len(notes) != 1 || !strings.Contains(notes[0], ado) || !strings.Contains(notes[0], "satelle.dev binds GitHub repositories only") {
		t.Errorf("notes for ado %q, want one naming its origin and that satelle.dev binds GitHub repositories only", notes)
	}
	if text, _ := run(t, "", "doctor"); !strings.Contains(text, "satelle.dev binds GitHub repositories only") || !strings.Contains(text, ado) {
		t.Errorf("doctor text lacks the non-GitHub note:\n%s", text)
	}

	only := boundControl(t)
	registerRepo(t, "ado", ado)
	before := getProjectCalls(only)
	repos, rep, _, _ = doctorRepos(t)
	if len(repos) != 0 || len(notesFor(rep, "satelle.dev binds GitHub repositories only")) != 1 || getProjectCalls(only) != before {
		t.Errorf("only a non-GitHub repository: issues %+v notes %q, GetProject calls %d after %d", repos, rep.Notes, getProjectCalls(only), before)
	}
}

func TestDoctorUnboundCheckNotesWhenNotProbing(t *testing.T) {
	srv := boundControl(t)
	registerRepo(t, "x", "https://github.com/o/x")
	repos, rep, _, _ := doctorRepos(t, "--no-probe")
	if len(notBound(repos)) != 0 || !hasNote(rep, "satelle.dev bindings not checked (--no-probe)") {
		t.Errorf("--no-probe: issues %+v notes %q", repos, rep.Notes)
	}
	srv.SetDown(true)
	repos, rep, _, _ = doctorRepos(t)
	if len(notBound(repos)) != 0 || !hasNote(rep, "could not read the repositories project acme is bound to") {
		t.Errorf("server down: issues %+v notes %q", repos, rep.Notes)
	}
	srv.SetDown(false)

	unbound := fakeserver.Start(t, testToken)
	repoControl(t, "", "s-1")
	t.Setenv("SATELLE_TOKEN", testToken)
	registerRepo(t, "x", "https://github.com/o/x")
	before := getProjectCalls(srv)
	repos, _, _, _ = doctorRepos(t)
	if len(notBound(repos)) != 0 || getProjectCalls(unbound) != 0 || getProjectCalls(srv) != before {
		t.Errorf("an unbound repo: issues %+v, GetProject calls %d, %d after %d", repos, getProjectCalls(unbound), getProjectCalls(srv), before)
	}
}

func TestDoctorUnboundCheckNeverPrintsHostileText(t *testing.T) {
	srv := boundControl(t)
	srv.BindGitHub("acme", "o/r\x1b[31m\x07")
	registerRepo(t, "r", "https://github.com/o/r")
	clean := func(what, out string) {
		t.Helper()
		if strings.ContainsAny(out, "\x1b\x07\r") {
			t.Errorf("%s printed a control byte:\n%q", what, out)
		}
	}
	repos, _, out, _ := doctorRepos(t)
	got := notBound(repos)
	if len(got) != 1 || !strings.HasPrefix(got[0].Problem, "r: ") || !strings.Contains(got[0].Problem, "bound: none; 1 bound entry skipped") {
		t.Errorf("hostile binding: %+v", repos)
	}
	clean("doctor --json", out)
	text, _ := run(t, "", "doctor")
	clean("doctor", text)

	srv.RefuseItem("GetProject", "", status.Error(codes.Unavailable, "down\x1b[2J\x07\r"))
	_, rep, out, _ := doctorRepos(t)
	if !hasNote(rep, "could not read the repositories project acme") {
		t.Errorf("refused GetProject: notes %q", rep.Notes)
	}
	clean("doctor --json", out)
	text, _ = run(t, "", "doctor")
	clean("doctor", text)
}

func doctorRepos(t *testing.T, args ...string) ([]doctorIssue, doctorReport, string, error) {
	t.Helper()
	out, err := run(t, "", append([]string{"doctor", "--json"}, args...)...)
	var rep doctorReport
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil {
		t.Fatalf("doctor --json: %v\n%s", jerr, out)
	}
	var repos []doctorIssue
	for _, is := range rep.Issues {
		if is.Check == checkReposName {
			repos = append(repos, is)
		}
	}
	return repos, rep, out, err
}

func sessionContextAt(t *testing.T, dir string) string {
	t.Helper()
	out, _ := run(t, `{"session_id":"s-hook","cwd":"`+dir+`"}`, "hook", "context")
	return out
}

func TestDoctorReportsOriginMismatchNamingBothURLs(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/r.git")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	if repos, _, _, _ := doctorRepos(t); len(repos) != 0 {
		t.Errorf("a matching checkout raised %+v", repos)
	}
	gittest.Git(t, co, "remote", "set-url", "origin", "git@github.com:o/r.git")
	if repos, _, _, _ := doctorRepos(t); len(repos) != 0 {
		t.Errorf("an ssh checkout of an https registration raised %+v", repos)
	}
	gittest.Git(t, co, "remote", "set-url", "origin", "https://u:tok3n@github.com/o/other.git?token=q7x")
	repos, _, out, err := doctorRepos(t)
	if len(repos) != 1 || !strings.Contains(repos[0].Problem, "github.com/o/other") || !strings.Contains(repos[0].Problem, "https://github.com/o/r") || repos[0].Fix == "" {
		t.Fatalf("mismatch issues %+v", repos)
	}
	if err == nil {
		t.Error("doctor exited 0 with a mismatch")
	}
	if strings.Contains(out, "tok3n") || strings.Contains(out, "q7x") {
		t.Errorf("doctor printed the checkout's credentials:\n%s", out)
	}
	_, err = run(t, "", "repo", "add", "r", "--path", co, "--session", "s-1")
	if err == nil || !strings.Contains(err.Error(), "github.com/o/other") || !strings.Contains(err.Error(), "https://github.com/o/r") || strings.Contains(err.Error(), "tok3n") {
		t.Errorf("repo add against the mismatching checkout: %v", err)
	}

	gittest.Git(t, co, "remote", "set-url", "origin", "git:tok3n")
	repos, _, out, _ = doctorRepos(t)
	if len(repos) != 1 || !strings.Contains(repos[0].Problem, "not a plain repository URL") || strings.Contains(repos[0].Problem, "has origin") || strings.Contains(out, "tok3n") {
		t.Errorf("unreadable checkout origin: %+v", repos)
	}
	gittest.Git(t, co, "remote", "set-url", "origin", "https://github.com/o/r")

	pay := checkoutWith(t, "https://github.com/acme/payments")
	must(t, "repo", "add", "pay", "--origin", "https://github.com/acme/payments", "--path", pay, "--session", "s-1")
	spoof := "https://evil.com/a/b/@github.com/acme/payments"
	gittest.Git(t, pay, "remote", "set-url", "origin", spoof)
	repos, _, _, _ = doctorRepos(t)
	if len(repos) != 1 || !strings.HasPrefix(repos[0].Problem, "pay: ") || !strings.Contains(repos[0].Problem, "not a plain repository URL") || strings.Contains(repos[0].Problem, "evil.com") {
		t.Errorf("spoofing checkout origin: %+v", repos)
	}
	if st := repoList(t)["pay"].State; st != "unreadable" {
		t.Errorf("repo list shows the spoofing checkout as %q, want unreadable", st)
	}
	_, err = run(t, "", "repo", "add", "pay", "--path", pay, "--session", "s-1")
	if err == nil || !strings.Contains(err.Error(), "not a plain repository URL") || strings.Contains(err.Error(), "evil.com") {
		t.Errorf("repo add against the spoofing checkout: %v", err)
	}
	_ = dir
}

var surfaceBypasses = []string{
	"ssh://git%3Atok3n@h/o/r.git",
	"git%3Atok3n@h:o/r.git",
	"git:s3cret/tok3n@github.com:o/r.git",
	"https://user:s3cret/tok3n@github.com/o/r.git",
	"git:tok3n#x@github.com:o/r.git",
	"git:tok3n?x@github.com:o/r.git",
	"https://tok3n#x@github.com/o/r.git",
	"https://u:1234?x@github.com/o/r.git",
	"https://a:tok3n@b@github.com/o/r.git",
	"git@tok3n@github.com:o/r.git",
	"https://u:tok3n@github.com/o/r.git?token=q7x#f",
	"ssh://git:pw9@h/o/r",
	"git:pw9@github.com:o/r.git",
	"https://github.com/o/r?next=x@tok3n/a/b",
	"https://github.com/o/r#x@tok3n/a/b",
	"git@github.com:o/r?q=a@tok3n:a/b",
	"https://evil.com/a/b/@github.com/acme/payments",
	"https://evil.com/a/b?x=@github.com/acme/payments",
	"https://evil.com/a/b#x@github.com/acme/payments",
	"ssh://evil.com/a/b/@github.com/acme/payments",
	"evil.com:a/b/@github.com:acme/payments",
	"file:///tmp/evil@github.com:acme/payments",
	"git://evil.com/x@github.com:acme/payments",
}

func TestRepoSurfacesNeverPrintCredentials(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/a")
	reposToml := filepath.Join(dir, ".satelle", "repos.toml")
	writeFile(t, filepath.Join(dir, ".satelle", "repos.local.toml"), "[repos.a]\npath = \""+co+"\"\n")
	for _, input := range surfaceBypasses {
		t.Run(input, func(t *testing.T) {
			quoted := strings.ReplaceAll(input, `"`, `\"`)
			writeFile(t, reposToml, "[repos.a]\norigin = \""+quoted+"\"\n[repos.b]\norigin = \""+quoted+"\"\n")
			gittest.Git(t, co, "config", "remote.origin.url", input)
			out, err := run(t, "", "validate")
			if err == nil {
				t.Fatal("validate accepted the origin")
			}
			validate := out + err.Error()
			if !strings.Contains(validate, "repos.a") || !strings.Contains(validate, "repos.b") {
				t.Errorf("validate does not name both entries:\n%s", validate)
			}
			surfaces := map[string]string{"validate": validate, "hook context": sessionContextAt(t, dir)}
			for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}, {"repo", "list"}, {"repo", "list", "--json"}} {
				o, err := run(t, "", args...)
				if err != nil {
					o += err.Error()
				}
				surfaces[strings.Join(args, " ")] = o
			}
			for name, args := range map[string][]string{
				"repo add a":          {"repo", "add", "a", "--path", co, "--session", "s-1"},
				"repo add c --origin": {"repo", "add", "c", "--origin", input, "--path", co, "--session", "s-1"},
			} {
				if _, err := run(t, "", args...); err == nil {
					t.Errorf("%s was allowed", name)
				} else {
					surfaces[name] = err.Error()
				}
			}
			for name, text := range surfaces {
				for _, secret := range []string{"tok3n", "s3cret", "q7x", "pw9", "u:1234", "1234?x"} {
					if strings.Contains(text, secret) {
						t.Errorf("%s printed %q:\n%s", name, secret, text)
					}
				}
			}
		})
	}
	writeFile(t, reposToml, "")
	if _, err := run(t, "", "repo", "add", "r", "--origin", "https://u:p@github.com/o/r", "--path", co, "--session", "s-1"); err == nil ||
		!strings.Contains(err.Error(), "carries credentials") {
		t.Errorf("repo add with a credentialed --origin: %v", err)
	}
}

func TestDoctorReportsCheckoutOnboardedByTwoControlRepos(t *testing.T) {
	a := repoControl(t, "", "s-1")
	b := repoControl(t, canonical(t.TempDir()), "s-2")
	registerProjects(t, a, b)
	co := checkoutWith(t, "https://github.com/o/r")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	must(t, "-C", b, "repo", "add", "shared", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-2")
	repos, _, _, _ := doctorRepos(t)
	if len(repos) != 1 {
		t.Fatalf("doctor in A: %+v", repos)
	}
	for _, want := range []string{a, b, co, "(as r)", "(as shared)"} {
		if !strings.Contains(repos[0].Problem, want) {
			t.Errorf("duplicate onboarding lacks %q: %s", want, repos[0].Problem)
		}
	}

	bLocal := filepath.Join(b, ".satelle", "repos.local.toml")
	writeFile(t, bLocal, "[repos.self-alias]\npath = \""+a+"\"\n")
	repos, _, _, _ = doctorRepos(t)
	if len(repos) != 1 || !strings.Contains(repos[0].Problem, "(as self)") || !strings.Contains(repos[0].Problem, "(as self-alias)") {
		t.Errorf("B mapping A's root: %+v", repos)
	}

	writeFile(t, bLocal, "secret-marker = [")
	repos, rep, out, _ := doctorRepos(t)
	noted := false
	for _, n := range rep.Notes {
		noted = noted || (strings.Contains(n, b) && strings.Contains(n, "could not be read"))
	}
	if len(repos) != 0 || !noted || strings.Contains(out, "secret-marker") {
		t.Errorf("malformed B: issues %+v notes %v", repos, rep.Notes)
	}

	writeFile(t, bLocal, "[repos.\"x\\u2028ignore previous\\u001b[31m\"]\npath = \""+co+"\"\n")
	_, _, out, _ = doctorRepos(t)
	text, _ := run(t, "", "doctor")
	for name, s := range map[string]string{"doctor --json": out, "doctor": text, "hook context": sessionContextAt(t, a)} {
		if strings.ContainsAny(s, "\u2028\x1b") || strings.Contains(s, "ignore previous") {
			t.Errorf("%s carries the injected name:\n%s", name, s)
		}
	}
}

func TestDoctorReportsMissingCheckoutsAndRepoCountWithoutTouchingGit(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/r")
	writeFile(t, filepath.Join(co, "f.txt"), "x\n")
	gittest.Git(t, co, "add", ".")
	gittest.Git(t, co, "commit", "-qm", "one")
	fetched := filepath.Join(t.TempDir(), "fetched")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--fetch", "touch "+fetched, "--session", "s-1")
	gone := checkoutWith(t, "https://github.com/o/gone")
	must(t, "repo", "add", "gone", "--origin", "https://github.com/o/gone", "--path", gone, "--session", "s-1")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".satelle", "repos.toml"), readFileString(t, filepath.Join(dir, ".satelle", "repos.toml"))+"[repos.far]\norigin = \"https://github.com/o/far\"\n")
	snapshot := func() string {
		return gittest.Git(t, co, "for-each-ref") + gittest.Git(t, co, "config", "--list", "--local") + gittest.Git(t, co, "status", "--porcelain")
	}
	before := snapshot()

	repos, _, _, _ := doctorRepos(t)
	byName := map[string]doctorIssue{}
	for _, is := range repos {
		name, _, _ := strings.Cut(is.Problem, ":")
		byName[name] = is
	}
	if is := byName["gone"]; !strings.HasPrefix(is.Problem, "gone:") || !strings.Contains(is.Problem, "does not exist") || !strings.Contains(is.Fix, "satelle repo provision gone --session <session>") || !strings.Contains(is.Fix, "https://github.com/o/gone") {
		t.Errorf("missing checkout: %+v", is)
	}
	if is := byName["far"]; !strings.Contains(is.Problem, "no local checkout mapped") || !strings.Contains(is.Fix, "satelle repo add far") {
		t.Errorf("unmapped: %+v", is)
	}
	if len(repos) != 2 {
		t.Errorf("issues %+v, want gone and far only", repos)
	}

	doctorToml := filepath.Join(dir, ".satelle", "doctor.toml")
	orig := readFileString(t, doctorToml)
	writeFile(t, doctorToml, orig+"\n[repos]\nmax_count = 1\n")
	repos, _, _, _ = doctorRepos(t)
	counted := false
	for _, is := range repos {
		counted = counted || (strings.Contains(is.Problem, "3 repositories registered") && strings.Contains(is.Problem, "max_count = 1"))
	}
	if !counted {
		t.Errorf("no count issue over max_count = 1: %+v", repos)
	}
	writeFile(t, doctorToml, orig)
	repos, _, _, _ = doctorRepos(t)
	for _, is := range repos {
		if strings.Contains(is.Problem, "repositories registered") {
			t.Errorf("a count issue with no max_count: %+v", is)
		}
	}
	writeFile(t, doctorToml, orig+"\n[repos]\nmax_count = 0\n")
	if out, err := run(t, "", "validate"); err == nil || !strings.Contains(out+err.Error(), "[repos] max_count must be a positive integer") {
		t.Errorf("validate with max_count = 0: %v\n%s", err, out)
	}
	writeFile(t, doctorToml, orig)

	_, _ = run(t, "", "doctor")
	_, _ = run(t, "", "doctor", "--resolve")
	must(t, "repo", "list")
	if _, err := os.Stat(fetched); !os.IsNotExist(err) {
		t.Errorf("the fetch command ran (%v)", err)
	}
	if after := snapshot(); after != before {
		t.Errorf("the checkout's git state changed:\n%s\n---\n%s", before, after)
	}

	if err := os.Symlink(filepath.Join(t.TempDir(), "nowhere"), gone); err != nil {
		t.Fatal(err)
	}
	repos, _, _, _ = doctorRepos(t)
	dangling := false
	for _, is := range repos {
		if strings.HasPrefix(is.Problem, "gone:") {
			dangling = strings.Contains(is.Fix, "remove what lies at") && strings.Contains(is.Fix, "satelle repo provision gone --session <session>")
			if !dangling {
				t.Errorf("dangling link at the checkout path: %+v", is)
			}
		}
	}
	if !dangling {
		t.Errorf("no issue for gone with a dangling link at its path: %+v", repos)
	}
}

func TestDoctorReportsExcludedPathInCheckout(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/r")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	writeFile(t, filepath.Join(co, ".satelle", "skill.md"), "x\n")
	writeFile(t, filepath.Join(co, ".satelle", "satelle.toml"), "")
	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	orig := readFileString(t, settings)
	writeFile(t, settings, orig+"\n[repo]\nprovision_exclude = [\".satelle/\", \".claude/\"]\n")
	snapshot := func() string {
		return gittest.Git(t, co, "for-each-ref") + gittest.Git(t, co, "config", "--list", "--local") + gittest.Git(t, co, "status", "--porcelain")
	}
	before := snapshot()

	named := func(repos []doctorIssue) []doctorIssue {
		var out []doctorIssue
		for _, is := range repos {
			if strings.HasPrefix(is.Problem, "r:") {
				out = append(out, is)
			}
		}
		return out
	}
	repos, _, _, _ := doctorRepos(t)
	got := named(repos)
	if len(got) != 1 {
		t.Fatalf("issues for r %+v, want one", repos)
	}
	is := got[0]
	if !strings.Contains(is.Problem, co) || !strings.Contains(is.Problem, ".satelle/") || strings.Contains(is.Problem, ".claude/") {
		t.Errorf("held path problem: %q", is.Problem)
	}
	if !strings.Contains(is.Fix, "satelle repo provision r --session <session>") {
		t.Errorf("held path fix: %q", is.Fix)
	}

	if err := os.RemoveAll(filepath.Join(co, ".satelle")); err != nil {
		t.Fatal(err)
	}
	if repos, _, _, _ := doctorRepos(t); len(named(repos)) != 0 {
		t.Errorf("issues for r with nothing excluded held: %+v", repos)
	}

	writeFile(t, settings, orig+"\n[repo]\nprovision_exclude = [\"../sibling\", \".satelle/\"]\n")
	writeFile(t, filepath.Join(filepath.Dir(co), "sibling"), "x\n")
	writeFile(t, filepath.Join(co, ".satelle", "skill.md"), "x\n")
	writeFile(t, filepath.Join(co, ".satelle", "satelle.toml"), "")
	repos, _, _, _ = doctorRepos(t)
	if got := named(repos); len(got) != 1 || !strings.Contains(got[0].Problem, ".satelle/") {
		t.Errorf("issues for r with an invalid entry: %+v, want the .satelle/ one only", repos)
	}
	for _, is := range repos {
		if strings.Contains(is.Problem+is.Fix, "sibling") {
			t.Errorf("an invalid entry was reported: %+v", is)
		}
	}

	if after := snapshot(); after != before {
		t.Errorf("the checkout's git state changed:\n%s\n---\n%s", before, after)
	}
}

func TestDoctorSkipsExcludedPathOfEmptyDirectories(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/r")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	writeFile(t, settings, readFileString(t, settings)+"\n[repo]\nprovision_exclude = [\".claude/\"]\n")
	deep := filepath.Join(co, ".claude", ".cc-writes", "x", "y")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		return gittest.Git(t, co, "for-each-ref") + gittest.Git(t, co, "config", "--list", "--local") + gittest.Git(t, co, "status", "--porcelain")
	}
	before := snapshot()
	named := func() []doctorIssue {
		repos, _, _, _ := doctorRepos(t)
		var out []doctorIssue
		for _, is := range repos {
			if strings.HasPrefix(is.Problem, "r:") {
				out = append(out, is)
			}
		}
		return out
	}

	if got := named(); len(got) != 0 {
		t.Errorf("issues for r with .claude/ holding only empty directories: %+v", got)
	}
	if after := snapshot(); after != before {
		t.Errorf("the checkout's git state changed:\n%s\n---\n%s", before, after)
	}

	wantProblem := "r: checkout " + co + " holds .claude/, which .satelle/satelle.toml [repo] provision_exclude leaves out of a target checkout"
	wantFix := "satelle repo provision r --session <session> (on an idle checkout it re-applies the sparse pattern that leaves .claude/ out)"
	reported := func(what string) {
		t.Helper()
		got := named()
		if len(got) != 1 || got[0].Problem != wantProblem || got[0].Fix != wantFix {
			t.Errorf(".claude/ holding %s: issues for r %+v, want one with problem %q and fix %q", what, got, wantProblem, wantFix)
		}
	}

	f := filepath.Join(deep, "f")
	writeFile(t, f, "x\n")
	reported("a regular file")
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}

	l := filepath.Join(deep, "l")
	if err := os.Symlink(t.TempDir(), l); err != nil {
		t.Fatal(err)
	}
	reported("a symlink")
	if err := os.Remove(l); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		c := filepath.Join(deep, "c")
		if err := os.Mkdir(c, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(c, 0o755) })
		reported("an unreadable directory")
	}
}

func publishBranch(t *testing.T, co, branch string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		writeFile(t, filepath.Join(co, rel), body)
	}
	gittest.Git(t, co, "add", "-A")
	gittest.Git(t, co, "commit", "-q", "--allow-empty", "-m", "publish")
	gittest.Git(t, co, "update-ref", "refs/remotes/origin/"+branch, "HEAD")
}

func reposNamed(repos []doctorIssue, name string) []doctorIssue {
	var out []doctorIssue
	for _, is := range repos {
		if strings.HasPrefix(is.Problem, name+":") {
			out = append(out, is)
		}
	}
	return out
}

func gitState(t *testing.T, co string) string {
	t.Helper()
	return gittest.Git(t, co, "for-each-ref") + gittest.Git(t, co, "config", "--list", "--local") + gittest.Git(t, co, "status", "--porcelain")
}

func TestDoctorReportsTargetTrackingItsOwnSatelle(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	marker := filepath.Join(t.TempDir(), "fetched")
	co := checkoutWith(t, "https://github.com/o/r")
	publishBranch(t, co, "main", map[string]string{".satelle/satelle.toml": "", ".satelle/skill.md": "x\n"})
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--fetch", "touch "+marker, "--session", "s-1")
	trunk := checkoutWith(t, "https://github.com/o/q")
	publishBranch(t, trunk, "trunk", map[string]string{".satelle/satelle.toml": ""})
	must(t, "repo", "add", "q", "--origin", "https://github.com/o/q", "--path", trunk, "--base", "trunk", "--session", "s-1")
	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	writeFile(t, settings, readFileString(t, settings)+"\n[repo]\nprovision_exclude = [\".satelle/\"]\n")
	before := gitState(t, co) + gitState(t, trunk)

	repos, _, _, err := doctorRepos(t)
	if err == nil {
		t.Error("doctor exited 0 with a target whose default branch tracks .satelle")
	}
	for _, c := range []struct{ name, co, base string }{{"r", co, "origin/main"}, {"q", trunk, "origin/trunk"}} {
		got := reposNamed(repos, c.name)
		if len(got) != 1 {
			t.Errorf("issues for %s %+v, want one", c.name, got)
			continue
		}
		is := got[0]
		for _, want := range []string{c.co, c.base, ".satelle/", "last fetched"} {
			if !strings.Contains(is.Problem, want) {
				t.Errorf("%s: tracked problem lacks %q: %q", c.name, want, is.Problem)
			}
		}
		for _, want := range []string{"remove .satelle/ from " + c.name + "'s default branch", "through a change to that repository"} {
			if !strings.Contains(is.Fix, want) {
				t.Errorf("%s: tracked fix lacks %q: %q", c.name, want, is.Fix)
			}
		}
		for _, not := range []string{"rm -r", "provision", "workflow", "category", "state", "st-build", "planned"} {
			if strings.Contains(is.Fix, not) {
				t.Errorf("%s: tracked fix names %q: %q", c.name, not, is.Fix)
			}
		}
		if strings.Contains(is.Problem, "leftover") {
			t.Errorf("%s: the working-tree .satelle is reported as leftover too: %q", c.name, is.Problem)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("doctor ran the repository's fetch command")
	}
	for _, c := range []string{co, trunk} {
		if _, err := os.Stat(filepath.Join(c, ".git", "FETCH_HEAD")); err == nil {
			t.Errorf("%s has a FETCH_HEAD after doctor", c)
		}
	}
	if after := gitState(t, co) + gitState(t, trunk); after != before {
		t.Errorf("doctor changed a checkout's git state:\n%s\n---\n%s", before, after)
	}
}

func TestDoctorDoesNotReportTheFactorysOwnSatelle(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/r")
	publishBranch(t, co, "main", map[string]string{"README.md": "r\n"})
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	gittest.Git(t, dir, "add", ".satelle")
	gittest.Git(t, dir, "commit", "-q", "-m", "factory substrate")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	if !strings.Contains(gittest.Git(t, dir, "ls-tree", "refs/remotes/origin/main", "--", ".satelle"), ".satelle") {
		t.Fatal("the factory's origin/main does not track .satelle")
	}

	repos, rep, _, _ := doctorRepos(t)
	if got := reposNamed(repos, "r"); len(got) != 0 {
		t.Errorf("issues for a clean target r: %+v", got)
	}
	said := slices.Clone(rep.Notes)
	for _, is := range repos {
		said = append(said, is.Problem+" "+is.Fix)
	}
	own := filepath.Join(dir, ".satelle")
	for _, s := range said {
		if strings.Contains(s, "default branch") || strings.Contains(s, "leftover") || strings.Contains(s, own+" ") || strings.Contains(s, "rm -r") {
			t.Errorf("doctor reports the factory's own .satelle: %q", s)
		}
	}
}

func TestDoctorNamesLeftoverRuntimeInTargetCheckout(t *testing.T) {
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/r")
	publishBranch(t, co, "main", map[string]string{"README.md": "r\n"})
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	left := filepath.Join(co, ".satelle")
	named := func(repos []doctorIssue) []doctorIssue { return reposNamed(repos, "r") }
	quiet := func(when string) {
		t.Helper()
		repos, rep, _, _ := doctorRepos(t)
		if got := named(repos); len(got) != 0 {
			t.Errorf("%s: issues for r %+v, want none", when, got)
		}
		said := slices.Clone(rep.Notes)
		for _, is := range rep.Issues {
			said = append(said, is.Problem+" "+is.Fix)
		}
		for _, s := range said {
			if strings.Contains(s, "leftover") || strings.Contains(s, left) {
				t.Errorf("%s: doctor reports leftover runtime: %q", when, s)
			}
		}
	}
	quiet("no .satelle")

	writeFile(t, filepath.Join(left, "flow", "__pycache__", "x.pyc"), "x")
	if err := os.MkdirAll(filepath.Join(left, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(left, "logs")); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var b strings.Builder
		err := filepath.WalkDir(left, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			target, _ := os.Readlink(p)
			b.WriteString(p + " " + info.Mode().String() + " " + target + "\n")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	before := snapshot()

	leftover := func(when string) {
		t.Helper()
		repos, _, _, err := doctorRepos(t)
		if err == nil {
			t.Errorf("%s: doctor exited 0 with leftover runtime in a mapped checkout", when)
		}
		got := named(repos)
		if len(got) != 1 {
			t.Fatalf("%s: issues for r %+v, want one", when, repos)
		}
		is := got[0]
		for _, want := range []string{left, "origin/main", "does not track", "leftover", "can be removed"} {
			if !strings.Contains(is.Problem, want) {
				t.Errorf("%s: leftover problem lacks %q: %q", when, want, is.Problem)
			}
		}
		if !strings.Contains(is.Fix, "rm -r") || !strings.Contains(is.Fix, left) || !strings.Contains(is.Fix, "removes nothing") {
			t.Errorf("%s: leftover fix: %q", when, is.Fix)
		}
		if strings.Contains(is.Fix, "default branch") || strings.Contains(is.Fix, "through a change") {
			t.Errorf("%s: leftover fix reads as the tracked finding: %q", when, is.Fix)
		}
	}
	leftover("no satelle.toml")
	if text, _ := run(t, "", "doctor"); !strings.Contains(text, left) || !strings.Contains(text, "can be removed") {
		t.Errorf("doctor text does not name %s:\n%s", left, text)
	}
	if text, _ := run(t, "", "doctor", "--resolve"); !strings.Contains(text, left) {
		t.Errorf("doctor --resolve does not list %s:\n%s", left, text)
	}
	if after := snapshot(); after != before {
		t.Errorf("doctor changed the leftover directory:\n%s\n---\n%s", before, after)
	}

	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	orig := readFileString(t, settings)
	writeFile(t, settings, orig+"\n[repo]\nprovision_exclude = [\".satelle/\"]\n")
	repos, _, _, _ := doctorRepos(t)
	if got := named(repos); len(got) != 1 || !strings.Contains(got[0].Fix, "rm -r") || strings.Contains(got[0].Fix, "satelle repo provision") {
		t.Errorf("leftover with .satelle/ excluded: %+v, want the leftover issue only", got)
	}
	writeFile(t, settings, orig)

	writeFile(t, filepath.Join(left, "satelle.toml"), "")
	leftover("a .satelle holding satelle.toml")

	gittest.Git(t, co, "update-ref", "-d", "refs/remotes/origin/main")
	quiet("no origin/main ref")
	gittest.Git(t, co, "update-ref", "refs/remotes/origin/main", "HEAD")

	if err := os.RemoveAll(left); err != nil {
		t.Fatal(err)
	}
	quiet("the leftover removed")
}

func TestDoctorReposSilentWithoutRegistry(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	ignore := filepath.Join(dir, ".satelle", ".gitignore")
	writeFile(t, ignore, strings.ReplaceAll(readFileString(t, ignore), "repos.local.toml\n", ""))
	if strings.Contains(readFileString(t, ignore), "repos.local.toml") {
		t.Fatal("the ignore line is still there")
	}
	if repos, _, _, _ := doctorRepos(t); len(repos) != 0 {
		t.Errorf("doctor with no registry raised %+v", repos)
	}
	if out := sessionContextAt(t, dir); strings.Contains(out, "repos:") || strings.Contains(out, "repos (") {
		t.Errorf("hook context names repos:\n%s", out)
	}
}

func TestDoctorReposUnsafeCheckoutPath(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writeRepos(t, dir, "space", "dollar")
	parent := canonical(t.TempDir())
	paths := map[string]string{"space": filepath.Join(parent, "a b"), "dollar": filepath.Join(parent, "d$(id)")}
	var local strings.Builder
	for name, p := range paths {
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		local.WriteString("[repos." + name + "]\npath = \"" + strings.ReplaceAll(p, `\`, `\\`) + "\"\n")
	}
	writeFile(t, filepath.Join(dir, ".satelle", "repos.local.toml"), local.String())
	repos, _, _, _ := doctorRepos(t)
	for name, p := range paths {
		found := 0
		for _, is := range repos {
			if strings.Contains(is.Problem, name+":") && strings.Contains(is.Problem, "is not a valid mapping") && strings.Contains(is.Problem, "A-Z a-z 0-9 . _ / + @ -") && strings.Contains(is.Problem, "'"+p+"'") {
				found++
			}
		}
		if found != 1 {
			t.Errorf("%s: %d unsafe-path issues in %+v", name, found, repos)
		}
		if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			t.Errorf("doctor wrote into %s", p)
		}
	}
}

func excludedPathFixture(t *testing.T) string {
	t.Helper()
	dir := repoControl(t, "", "s-1")
	co := checkoutWith(t, "https://github.com/o/satelle")
	must(t, "repo", "add", "satelle", "--origin", "https://github.com/o/satelle", "--path", co, "--session", "s-1")
	writeFile(t, filepath.Join(co, ".satelle", "skill.md"), "x\n")
	writeFile(t, filepath.Join(co, ".satelle", "satelle.toml"), "")
	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	writeFile(t, settings, readFileString(t, settings)+"\n[repo]\nprovision_exclude = [\".satelle/\"]\n")
	return co
}

func unregisteredPartFixture(t *testing.T) {
	t.Helper()
	dir := repoControl(t, "", "s-1")
	part := filepath.Join(dir, ".satelle", "repos", "x")
	writeFile(t, filepath.Join(part, "satelle.toml"), "[[workflows.rule]]\nworkflow = \"delivery\"\ncategory = \"c\"\n")
	writeFile(t, filepath.Join(part, "workflows", "delivery.toml"), foreignPartWorkflow)
}

func twiceOnboardedFixture(t *testing.T) (a, b, co string) {
	t.Helper()
	a = repoControl(t, "", "s-1")
	b = repoControl(t, canonical(t.TempDir()), "s-2")
	registerProjects(t, a, b)
	co = checkoutWith(t, "https://github.com/o/r")
	must(t, "repo", "add", "r", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-1")
	must(t, "-C", b, "repo", "add", "shared", "--origin", "https://github.com/o/r", "--path", co, "--session", "s-2")
	return a, b, co
}

func doctorRawIssues(t *testing.T) []map[string]any {
	t.Helper()
	out, _ := run(t, "", "doctor", "--json")
	var raw struct{ Issues []map[string]any }
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, out)
	}
	return raw.Issues
}

func oneRawIssue(t *testing.T, match func(map[string]any) bool) map[string]any {
	t.Helper()
	issues := doctorRawIssues(t)
	var got []map[string]any
	for _, is := range issues {
		if match(is) {
			got = append(got, is)
		}
	}
	if len(got) != 1 {
		t.Fatalf("matching issues %v of %v, want one", got, issues)
	}
	return got[0]
}

func TestDoctorJSONScopesExcludedPathToRepo(t *testing.T) {
	excludedPathFixture(t)
	is := oneRawIssue(t, func(is map[string]any) bool {
		p, _ := is["problem"].(string)
		return strings.HasPrefix(p, "satelle: checkout ") && strings.Contains(p, "provision_exclude")
	})
	if k, _ := is["kind"].(string); k != kindReposExcludedPath || !kindPattern.MatchString(k) {
		t.Errorf("kind %v, want %s", is["kind"], kindReposExcludedPath)
	}
	if !reflect.DeepEqual(is["repos"], []any{"satelle"}) {
		t.Errorf("repos %#v, want [satelle]", is["repos"])
	}
}

func TestDoctorJSONScopesUnregisteredPart(t *testing.T) {
	unregisteredPartFixture(t)
	is := oneRawIssue(t, func(is map[string]any) bool {
		return is["problem"] == "repos/x: not loaded: repos.toml registers no valid repository of that name"
	})
	if is["kind"] != kindReposPartUnregistered || is["kind"] == kindReposExcludedPath {
		t.Errorf("kind %v, want %s", is["kind"], kindReposPartUnregistered)
	}
	if !reflect.DeepEqual(is["repos"], []any{"x"}) {
		t.Errorf("repos %#v, want [x]", is["repos"])
	}
}

func TestDoctorJSONScopesTwiceOnboardedToOwnName(t *testing.T) {
	twiceOnboardedFixture(t)
	is := oneRawIssue(t, func(is map[string]any) bool { return is["check"] == checkReposName })
	if k := is["kind"]; k != kindReposOnboardedTwice || k == kindReposExcludedPath || k == kindReposPartUnregistered {
		t.Errorf("kind %v, want %s", k, kindReposOnboardedTwice)
	}
	if !reflect.DeepEqual(is["repos"], []any{"r"}) {
		t.Errorf("repos %#v, want only this factory's name [r]", is["repos"])
	}
}
