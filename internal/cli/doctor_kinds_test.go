package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func sameIssue(a, b doctorIssue) bool { return reflect.DeepEqual(a, b) }

func sameIssues(a, b []doctorIssue) bool { return slices.EqualFunc(a, b, sameIssue) }

var kindPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func doctorKinds(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "doctor_kinds.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if !strings.HasPrefix(n.Name, "kind") {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Errorf("%s is not a string literal", n.Name)
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				kinds[n.Name] = v
			}
		}
	}
	if len(kinds) == 0 {
		t.Fatal("doctor_kinds.go declares no kind constants")
	}
	return kinds
}

func TestDoctorKindsAreLowerCaseAndUnique(t *testing.T) {
	seen := map[string]string{}
	for name, v := range doctorKinds(t) {
		if !kindPattern.MatchString(v) {
			t.Errorf("%s = %q is not a lower-case identifier", name, v)
		}
		if other, dup := seen[v]; dup {
			t.Errorf("%s and %s share the kind %q", name, other, v)
		}
		seen[v] = name
	}
}

func TestEveryDoctorIssueLiteralNamesAKind(t *testing.T) {
	kinds := doctorKinds(t)
	used := map[string]bool{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	isIssue := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == "doctorIssue"
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		check := func(lit *ast.CompositeLit) {
			if len(lit.Elts) == 0 {
				return
			}
			n := 0
			for _, e := range lit.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "Kind" {
					continue
				}
				n++
				v, ok := kv.Value.(*ast.Ident)
				if !ok {
					t.Errorf("%s: Kind is not a kind constant", fset.Position(kv.Pos()))
					continue
				}
				if _, ok := kinds[v.Name]; !ok {
					t.Errorf("%s: Kind %s is not declared in doctor_kinds.go", fset.Position(kv.Pos()), v.Name)
					continue
				}
				used[v.Name] = true
			}
			if n != 1 {
				t.Errorf("%s: doctorIssue literal has %d Kind keys, want 1", fset.Position(lit.Pos()), n)
			}
		}
		ast.Inspect(f, func(node ast.Node) bool {
			lit, ok := node.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if isIssue(lit.Type) {
				check(lit)
			}
			if at, ok := lit.Type.(*ast.ArrayType); ok && isIssue(at.Elt) {
				for _, e := range lit.Elts {
					if el, ok := e.(*ast.CompositeLit); ok && el.Type == nil {
						check(el)
					}
				}
			}
			return true
		})
	}
	for name := range kinds {
		if !used[name] {
			t.Errorf("kind constant %s names no doctorIssue literal", name)
		}
	}
}

func TestDoctorHelpNamesKindAndRepos(t *testing.T) {
	help := strings.Join(strings.Fields(must(t, "doctor", "--help")), " ")
	for _, want := range []string{
		"kind, a stable lower-case identifier of its diagnostic",
		"repos, a list of repository names",
		"Only the repos check fills repos",
		"Every other issue has an empty repos list",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("doctor --help lacks %q:\n%s", want, help)
		}
	}
}
