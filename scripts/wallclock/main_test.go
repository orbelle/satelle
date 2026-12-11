package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/substratetest"
)

const fixtureModule = "module example.com/m\n\ngo 1.22\n"

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = fixtureModule
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runLint(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func lineOf(t *testing.T, src, needle string) int {
	t.Helper()
	i := strings.Index(src, needle)
	if i < 0 {
		t.Fatalf("fixture lacks %q", needle)
	}
	return 1 + strings.Count(src[:i], "\n")
}

func testFile(imports string, body string) string {
	return "package x\n\nimport (\n" + imports + ")\n\n" + body
}

const stdImports = "\t\"context\"\n\t\"net/http\"\n\t\"testing\"\n\t\"time\"\n"

func TestHelperBoundPassesAtAnyLength(t *testing.T) {
	src := testFile(stdImports+"\t\"example.com/m/internal/wallclocktest\"\n", `
var _ = http.Client{}

func eventually(t testing.TB, budget time.Duration, f func() bool) {}

func TestX(t *testing.T) {
	ctx := context.Background()
	s := time.Now()
	<-time.After(wallclocktest.Bound(t, "drain", time.Millisecond))
	c, cancel := context.WithTimeout(ctx, wallclocktest.Bound(t, "r", 2*time.Second))
	defer cancel()
	_ = c
	if time.Since(s) > wallclocktest.Bound(t, "r", time.Hour) {
		t.Fatal("slow")
	}
	eventually(t, wallclocktest.Bound(t, "r", time.Second), func() bool { return true })
}
`)
	dir := writeTree(t, map[string]string{"x_test.go": src})
	code, out, errOut := runLint(t, "check", dir)
	if code != 0 || out != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q; want exit 0 and no violation", code, out, errOut)
	}
}

func TestHelperBoundNeedsAReason(t *testing.T) {
	src := testFile(stdImports+"\t\"example.com/m/internal/wallclocktest\"\n", `
var _ = http.Client{}
var _ = context.Background

func TestX(t *testing.T) {
	<-time.After(wallclocktest.Bound(t, "", time.Second))
}
`)
	dir := writeTree(t, map[string]string{"x_test.go": src})
	code, out, _ := runLint(t, "check", dir)
	want := fmt.Sprintf("x_test.go:%d: wallclocktest.Bound needs a non-empty reason\n", lineOf(t, src, "wallclocktest.Bound(t, \"\""))
	if code != 1 || out != want {
		t.Fatalf("exit %d, stdout %q; want exit 1 and %q", code, out, want)
	}
}

type flagCase struct {
	name   string
	files  map[string]string
	needle string
	want   string
}

func checkFlags(t *testing.T, cases []flagCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.files["x_test.go"]
			dir := writeTree(t, tc.files)
			code, out, _ := runLint(t, "check", dir)
			prefix := fmt.Sprintf("x_test.go:%d: %s is under 30s", lineOf(t, src, tc.needle), tc.want)
			if code != 1 || !strings.HasPrefix(out, prefix) || strings.Count(out, "\n") != 1 {
				t.Fatalf("exit %d, stdout %q; want exit 1 and one line starting %q", code, out, prefix)
			}
		})
	}
}

func body(code string) string {
	return testFile(stdImports, "var _ = http.Client{}\nvar _ = context.Background\n\nfunc TestX(t *testing.T) {\n"+code+"\n}\n")
}

func TestCheckFlagsTimeAfter(t *testing.T) {
	checkFlags(t, []flagCase{
		{name: "literal", files: map[string]string{"x_test.go": body("\t<-time.After(2*time.Second)")}, needle: "time.After(", want: "time.After 2s"},
		{
			name: "same-directory constant",
			files: map[string]string{
				"x_test.go":     body("\t<-time.After(hangBound)"),
				"bound_test.go": "package x\n\nimport \"time\"\n\nconst hangBound = 10 * time.Second\n",
			},
			needle: "time.After(", want: "time.After 10s",
		},
		{name: "new timer", files: map[string]string{"x_test.go": body("\t_ = time.NewTimer(time.Second)")}, needle: "time.NewTimer(", want: "time.NewTimer 1s"},
		{name: "deadline from a local", files: map[string]string{"x_test.go": body("\tbudget := 500*time.Millisecond\n\t_ = time.Now().Add(budget)")}, needle: "time.Now().Add(", want: "time.Now().Add 500ms"},
	})
}

func TestCheckFlagsTimeoutArgument(t *testing.T) {
	helper := "\nfunc eventually(t testing.TB, budget time.Duration, f func() bool) {}\n"
	checkFlags(t, []flagCase{
		{name: "same-directory helper", files: map[string]string{"x_test.go": body("\teventually(t, 2*time.Second, func() bool { return true })") + helper}, needle: "eventually(t, 2", want: "timeout argument eventually.budget 2s"},
		{name: "context timeout", files: map[string]string{"x_test.go": body("\t_, cancel := context.WithTimeout(context.Background(), 5*time.Second)\n\tcancel()")}, needle: "context.WithTimeout(", want: "context.WithTimeout 5s"},
		{name: "timeout field", files: map[string]string{"x_test.go": body("\t_ = &http.Client{Timeout: time.Second}")}, needle: "Timeout: time", want: "timeout field Timeout 1s"},
		{
			name: "another module package",
			files: map[string]string{
				"x_test.go":      testFile(stdImports+"\t\"example.com/m/other\"\n", "var _ = http.Client{}\nvar _ = context.Background\n\nfunc TestX(t *testing.T) {\n\t<-time.After(other.Beat + other.Beat)\n}\n"),
				"other/other.go": "package other\n\nimport \"time\"\n\nconst Beat = time.Second\n",
			},
			needle: "time.After(", want: "time.After 2s",
		},
	})
}

func TestCheckFlagsElapsedComparison(t *testing.T) {
	checkFlags(t, []flagCase{
		{name: "if since", files: map[string]string{"x_test.go": body("\ts := time.Now()\n\tif time.Since(s) > 2*time.Second {\n\t\tt.Fatal(\"slow\")\n\t}")}, needle: "time.Since(s) >", want: "elapsed comparison 2s"},
		{name: "if init", files: map[string]string{"x_test.go": body("\ts := time.Now()\n\tif took := time.Since(s); took >= time.Second {\n\t\tt.Fatal(\"slow\")\n\t}")}, needle: "took >=", want: "elapsed comparison 1s"},
		{name: "polling loop", files: map[string]string{"x_test.go": body("\ts := time.Now()\n\tfor time.Since(s) < 3*time.Second {\n\t}")}, needle: "time.Since(s) <", want: "elapsed comparison 3s"},
	})
}

func TestCheckLeavesNonDeadlinesAlone(t *testing.T) {
	cases := map[string]map[string]string{
		"sleep":           {"x_test.go": body("\ttime.Sleep(10*time.Millisecond)")},
		"ticker":          {"x_test.go": body("\t_ = time.NewTicker(time.Millisecond)")},
		"lower bound":     {"x_test.go": body("\ts := time.Now()\n\tif took := time.Since(s); took < time.Second {\n\t\tt.Fatal(\"fast\")\n\t}")},
		"at the floor":    {"x_test.go": body("\t<-time.After(30*time.Second)")},
		"above the floor": {"x_test.go": body("\t<-time.After(time.Minute)")},
		"parameter":       {"x_test.go": body("") + "\nfunc wait(d time.Duration) { <-time.After(d) }\n"},
		"non-test file":   {"x_test.go": body(""), "pkg/run.go": "package pkg\n\nimport \"time\"\n\nfunc Wait() { <-time.After(time.Second) }\n"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, files)
			code, out, errOut := runLint(t, "check", dir)
			if code != 0 || out != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit 0", code, out, errOut)
			}
		})
	}
}

func TestFoldTakesTheSmallestTagVariant(t *testing.T) {
	checkFlags(t, []flagCase{{
		name: "smallest",
		files: map[string]string{
			"x_test.go":        body("\t<-time.After(b)"),
			"x_linux_test.go":  "package x\n\nimport \"time\"\n\nconst b = time.Second\n",
			"x_darwin_test.go": "package x\n\nimport \"time\"\n\nconst b = time.Minute\n",
		},
		needle: "time.After(", want: "time.After 1s",
	}})
}

func TestCheckRefusesBadUsageAndParseErrors(t *testing.T) {
	if code, _, _ := runLint(t, "strip"); code != 2 {
		t.Fatalf("bad usage exit %d, want 2", code)
	}
	dir := writeTree(t, map[string]string{"x_test.go": "package x\n\nfunc {"})
	for _, mode := range []string{"check", "report"} {
		if code, _, _ := runLint(t, mode, dir); code != 2 {
			t.Fatalf("%s on a parse error exit %d, want 2", mode, code)
		}
	}
}

func TestReportGroupsByPackageAndExitsZero(t *testing.T) {
	helper := "\nfunc eventually(t testing.TB, budget time.Duration, f func() bool) {}\n"
	files := map[string]string{
		"x_test.go":       body("\t<-time.After(time.Second)"),
		"a/a_test.go":     body("\t_ = &http.Client{Timeout: 2*time.Second}\n\teventually(t, time.Second, func() bool { return true })") + helper,
		"b/b_test.go":     body("\t_, cancel := context.WithTimeout(context.Background(), 5*time.Second)\n\tcancel()"),
		"tests/e_test.go": body("\ts := time.Now()\n\tfor time.Since(s) < 3*time.Second {\n\t}"),
	}
	dir := writeTree(t, files)
	code, out, _ := runLint(t, "report", dir)
	want := `.: 1 violation(s)
  x_test.go:14: time.After 1s is under 30s; pass it through wallclocktest.Bound with its reason
a: 2 violation(s)
  a/a_test.go:14: timeout field Timeout 2s is under 30s; pass it through wallclocktest.Bound with its reason
  a/a_test.go:15: timeout argument eventually.budget 1s is under 30s; pass it through wallclocktest.Bound with its reason
b: 1 violation(s)
  b/b_test.go:14: context.WithTimeout 5s is under 30s; pass it through wallclocktest.Bound with its reason
tests: 1 violation(s)
  tests/e_test.go:15: elapsed comparison 3s is under 30s; pass it through wallclocktest.Bound with its reason
wallclock: 5 violation(s) in 4 package(s)
`
	if code != 0 || out != want {
		t.Fatalf("exit %d, report:\n%s\nwant exit 0 and:\n%s", code, out, want)
	}
}

var (
	headingLine   = regexp.MustCompile(`^(\S+): (\d+) violation\(s\)$`)
	violationLine = regexp.MustCompile(`^  (\S+\.go):(\d+): `)
	summaryLine   = regexp.MustCompile(`^wallclock: (\d+) violation\(s\) in (\d+) package\(s\)$`)
	oracleLine    = regexp.MustCompile(`time\.After\(\s*(\d+)\s*\*\s*time\.(Millisecond|Second)\s*\)|context\.WithTimeout\([^,]*,\s*(\d+)\s*\*\s*time\.(Millisecond|Second)\s*\)`)
)

var oracleSkip = map[string]bool{".git": true, ".satelle": true, "node_modules": true, "testdata": true, "vendor": true}

func oracle(t *testing.T, root string) map[string]bool {
	t.Helper()
	hits := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if p != root && (oracleSkip[d.Name()] || rel == "internal/wallclocktest" || rel == "scripts/wallclock") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for n := 1; sc.Scan(); n++ {
			for _, m := range oracleLine.FindAllStringSubmatch(sc.Text(), -1) {
				count, unit := m[1], m[2]
				if count == "" {
					count, unit = m[3], m[4]
				}
				v, _ := strconv.Atoi(count)
				d := time.Duration(v) * time.Millisecond
				if unit == "Second" {
					d = time.Duration(v) * time.Second
				}
				if d > 0 && d < 30*time.Second {
					hits[fmt.Sprintf("%s:%d", rel, n)] = true
				}
			}
		}
		return sc.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func TestReportOnTheRepositoryTree(t *testing.T) {
	root := substratetest.ModuleRoot(t)
	code, out, errOut := runLint(t, "report", root)
	if code != 0 {
		t.Fatalf("report exit %d: %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	reported := map[string]string{}
	headings := map[string]bool{}
	current, want, got, total := "", 0, 0, 0
	closeGroup := func() {
		if current != "" && got != want {
			t.Errorf("heading %s says %d violation(s), %d listed", current, want, got)
		}
	}
	for i, line := range lines {
		if m := summaryLine.FindStringSubmatch(line); m != nil {
			if i != len(lines)-1 {
				t.Fatalf("summary %q is not the last line", line)
			}
			closeGroup()
			if n, _ := strconv.Atoi(m[1]); n != total {
				t.Errorf("summary counts %d violation(s), %d listed", n, total)
			}
			if n, _ := strconv.Atoi(m[2]); n != len(headings) {
				t.Errorf("summary counts %d package(s), %d headings", n, len(headings))
			}
			continue
		}
		if m := headingLine.FindStringSubmatch(line); m != nil {
			closeGroup()
			if headings[m[1]] {
				t.Errorf("heading %s repeats", m[1])
			}
			headings[m[1]] = true
			current, got = m[1], 0
			want, _ = strconv.Atoi(m[2])
			continue
		}
		if m := violationLine.FindStringSubmatch(line); m != nil {
			if path.Dir(m[1]) != current {
				t.Errorf("%s listed under heading %s", m[1], current)
			}
			reported[m[1]+":"+m[2]] = current
			got++
			total++
			continue
		}
		t.Fatalf("line %d is neither a heading, a violation nor the summary: %q", i+1, line)
	}
	if !summaryLine.MatchString(lines[len(lines)-1]) {
		t.Fatalf("report does not end with the summary: %q", lines[len(lines)-1])
	}
	hits := oracle(t, root)
	for hit := range hits {
		dir, ok := reported[hit]
		if !ok {
			t.Errorf("the oracle found %s and the report does not list it", hit)
			continue
		}
		if file := hit[:strings.LastIndex(hit, ":")]; dir != path.Dir(file) {
			t.Errorf("%s listed under %s", hit, dir)
		}
		if !headings[path.Dir(hit[:strings.LastIndex(hit, ":")])] {
			t.Errorf("no heading for the directory of %s", hit)
		}
	}
}
