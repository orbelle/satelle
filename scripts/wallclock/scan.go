package main

import (
	"bufio"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const floor = 30 * time.Second

const helperDir = "internal/wallclocktest"

var (
	boundParam = regexp.MustCompile(`(?i)timeout|deadline|budget|within|bound|ceiling|limit|wait`)
	boundField = regexp.MustCompile(`(?i)timeout|deadline`)
)

var skipDirs = map[string]bool{
	".git":         true,
	".satelle":     true,
	"node_modules": true,
	"testdata":     true,
	"vendor":       true,
}

type violation struct {
	path  string
	dir   string
	line  int
	col   int
	shape string
	bound string
}

func (v violation) text() string {
	if v.bound == "" {
		return fmt.Sprintf("%s:%d: %s needs a non-empty reason", v.path, v.line, v.shape)
	}
	return fmt.Sprintf("%s:%d: %s %s is under %s; pass it through wallclocktest.Bound with its reason", v.path, v.line, v.shape, v.bound, floor)
}

type linter struct {
	root   string
	module string
	fset   *token.FileSet
	dirs   map[string]*dirInfo
	err    error
}

type dirInfo struct {
	files     map[string]*fileCtx
	consts    map[string][]constDef
	specs     map[*ast.ValueSpec]bool
	funcs     map[string][]param
	values    map[string]*folded
	resolving map[string]bool
}

type constDef struct {
	expr ast.Expr
	file *fileCtx
}

type param struct {
	name string
	dur  bool
}

type fileCtx struct {
	l       *linter
	di      *dirInfo
	path    string
	file    *ast.File
	imports map[string]string
}

func newLinter(root string) (*linter, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	module, err := modulePath(abs)
	if err != nil {
		return nil, err
	}
	return &linter{root: abs, module: module, fset: token.NewFileSet(), dirs: map[string]*dirInfo{}}, nil
}

func modulePath(root string) (string, error) {
	f, err := os.Open(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", errors.New("go.mod names no module")
}

func (l *linter) rel(p string) string {
	r, err := filepath.Rel(l.root, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(r)
}

func inScope(rel string) bool {
	if !strings.HasSuffix(rel, ".go") {
		return false
	}
	if strings.HasSuffix(rel, "_test.go") {
		return true
	}
	dir := path.Dir(rel)
	return strings.HasPrefix(dir, "internal/") && strings.HasSuffix(path.Base(dir), "test")
}

func (l *linter) scan() ([]violation, error) {
	var paths []string
	err := filepath.WalkDir(l.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := l.rel(p)
		if d.IsDir() {
			if p != l.root && (skipDirs[d.Name()] || rel == helperDir) {
				return filepath.SkipDir
			}
			return nil
		}
		if inScope(rel) {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []violation
	for _, p := range paths {
		di, err := l.load(filepath.Dir(p))
		if err != nil {
			return nil, err
		}
		out = append(out, di.files[p].check()...)
		if l.err != nil {
			return nil, l.err
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.dir != b.dir {
			return a.dir < b.dir
		}
		if a.path != b.path {
			return a.path < b.path
		}
		if a.line != b.line {
			return a.line < b.line
		}
		return a.col < b.col
	})
	return out, nil
}

func (l *linter) load(dir string) (*dirInfo, error) {
	if di, ok := l.dirs[dir]; ok {
		return di, nil
	}
	di := &dirInfo{
		files:     map[string]*fileCtx{},
		consts:    map[string][]constDef{},
		specs:     map[*ast.ValueSpec]bool{},
		funcs:     map[string][]param{},
		values:    map[string]*folded{},
		resolving: map[string]bool{},
	}
	l.dirs[dir] = di
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return di, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(l.fset, p, nil, 0)
		if err != nil {
			return nil, err
		}
		fc := &fileCtx{l: l, di: di, path: p, file: f, imports: importNames(f)}
		di.files[p] = fc
		di.collect(fc)
	}
	return di, nil
}

func importNames(f *ast.File) map[string]string {
	names := map[string]string{}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		name := path.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "_" || name == "." {
			continue
		}
		names[name] = p
	}
	return names
}

func (di *dirInfo) collect(fc *fileCtx) {
	for _, d := range fc.file.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			if d.Tok != token.CONST && d.Tok != token.VAR {
				continue
			}
			var last []ast.Expr
			for _, s := range d.Specs {
				vs := s.(*ast.ValueSpec)
				if len(vs.Values) > 0 || d.Tok == token.VAR {
					last = vs.Values
				}
				di.specs[vs] = true
				for i, n := range vs.Names {
					if i < len(last) {
						di.consts[n.Name] = append(di.consts[n.Name], constDef{expr: last[i], file: fc})
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil {
				di.funcs[d.Name.Name] = fc.params(d.Type)
			}
		}
	}
}

func (fc *fileCtx) params(ft *ast.FuncType) []param {
	var out []param
	for _, field := range ft.Params.List {
		dur := fc.isDurationType(field.Type)
		if len(field.Names) == 0 {
			out = append(out, param{dur: dur})
		}
		for _, n := range field.Names {
			out = append(out, param{name: n.Name, dur: dur})
		}
	}
	return out
}

func (fc *fileCtx) isDurationType(e ast.Expr) bool {
	name, ok := fc.pkgSel(e, "time")
	return ok && name == "Duration"
}

func (fc *fileCtx) pkgSel(e ast.Expr, importPath string) (string, bool) {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok || x.Obj != nil || fc.imports[x.Name] != importPath {
		return "", false
	}
	return sel.Sel.Name, true
}

func (fc *fileCtx) violation(at token.Pos, shape, bound string) violation {
	pos := fc.l.fset.Position(at)
	rel := fc.l.rel(fc.path)
	return violation{path: rel, dir: path.Dir(rel), line: pos.Line, col: pos.Column, shape: shape, bound: bound}
}

func (fc *fileCtx) check() []violation {
	var out []violation
	forConds := map[ast.Expr]bool{}
	ast.Inspect(fc.file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ForStmt:
			markConds(n.Cond, forConds)
		case *ast.CallExpr:
			out = append(out, fc.checkCall(n)...)
		case *ast.CompositeLit:
			out = append(out, fc.checkFields(n)...)
		case *ast.BinaryExpr:
			if v, ok := fc.checkComparison(n, forConds[n]); ok {
				out = append(out, v)
			}
		}
		return true
	})
	return out
}

func markConds(e ast.Expr, set map[ast.Expr]bool) {
	switch c := e.(type) {
	case nil:
	case *ast.ParenExpr:
		markConds(c.X, set)
	case *ast.BinaryExpr:
		if c.Op == token.LAND {
			markConds(c.X, set)
			markConds(c.Y, set)
			return
		}
		set[c] = true
	}
}

func (fc *fileCtx) checkCall(n *ast.CallExpr) []violation {
	if name, ok := fc.pkgSel(n.Fun, "time"); ok {
		switch name {
		case "After", "NewTimer", "AfterFunc":
			return fc.deadline(n, 0, "time."+name)
		}
		return nil
	}
	if name, ok := fc.pkgSel(n.Fun, "context"); ok {
		switch name {
		case "WithTimeout", "WithTimeoutCause":
			return fc.deadline(n, 1, "context."+name)
		}
		return nil
	}
	if name, ok := fc.pkgSel(n.Fun, fc.l.module+"/"+helperDir); ok {
		if name == "Bound" {
			return fc.checkReason(n)
		}
		return nil
	}
	switch fun := n.Fun.(type) {
	case *ast.SelectorExpr:
		if fun.Sel.Name == "Add" && fc.isNow(fun.X) {
			return fc.deadline(n, 0, "time.Now().Add")
		}
	case *ast.Ident:
		return fc.checkTimeoutArgs(n, fun)
	}
	return nil
}

func (fc *fileCtx) isNow(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	name, ok := fc.pkgSel(call.Fun, "time")
	return ok && name == "Now"
}

func (fc *fileCtx) deadline(n *ast.CallExpr, arg int, shape string) []violation {
	if len(n.Args) <= arg {
		return nil
	}
	f, ok := fc.underFloor(n.Args[arg])
	if !ok {
		return nil
	}
	return []violation{fc.violation(n.Pos(), shape, f.String())}
}

func (fc *fileCtx) checkReason(n *ast.CallExpr) []violation {
	if len(n.Args) < 2 {
		return nil
	}
	f, ok := fc.fold(n.Args[1], 0)
	if !ok || f.v.Kind() != constant.String || strings.TrimSpace(constant.StringVal(f.v)) != "" {
		return nil
	}
	return []violation{fc.violation(n.Pos(), "wallclocktest.Bound", "")}
}

func (fc *fileCtx) checkTimeoutArgs(n *ast.CallExpr, fun *ast.Ident) []violation {
	if fun.Obj != nil && fun.Obj.Kind != ast.Fun {
		return nil
	}
	params := fc.di.funcs[fun.Name]
	var out []violation
	for i, a := range n.Args {
		if i >= len(params) {
			break
		}
		p := params[i]
		if !p.dur || !boundParam.MatchString(p.name) {
			continue
		}
		if f, ok := fc.underFloor(a); ok {
			out = append(out, fc.violation(n.Pos(), "timeout argument "+fun.Name+"."+p.name, f.String()))
		}
	}
	return out
}

func (fc *fileCtx) checkFields(n *ast.CompositeLit) []violation {
	var out []violation
	for _, elt := range n.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || !boundField.MatchString(key.Name) {
			continue
		}
		if f, ok := fc.underFloor(kv.Value); ok && f.dur {
			out = append(out, fc.violation(kv.Pos(), "timeout field "+key.Name, f.String()))
		}
	}
	return out
}

func (fc *fileCtx) checkComparison(n *ast.BinaryExpr, inFor bool) (violation, bool) {
	switch n.Op {
	case token.GTR, token.GEQ, token.LSS, token.LEQ:
	default:
		return violation{}, false
	}
	xe, ye := fc.isElapsed(n.X, 0), fc.isElapsed(n.Y, 0)
	if xe == ye {
		return violation{}, false
	}
	other := n.Y
	if ye {
		other = n.X
	}
	greater := (xe && (n.Op == token.GTR || n.Op == token.GEQ)) || (ye && (n.Op == token.LSS || n.Op == token.LEQ))
	if greater == inFor {
		return violation{}, false
	}
	f, ok := fc.underFloor(other)
	if !ok {
		return violation{}, false
	}
	return fc.violation(n.Pos(), "elapsed comparison", f.String()), true
}

func (fc *fileCtx) isElapsed(e ast.Expr, depth int) bool {
	if depth > maxDepth {
		return false
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		return fc.isElapsed(x.X, depth+1)
	case *ast.CallExpr:
		name, ok := fc.pkgSel(x.Fun, "time")
		return ok && (name == "Since" || name == "Until")
	case *ast.Ident:
		if x.Obj == nil || x.Obj.Kind != ast.Var {
			return false
		}
		init := initialiser(x)
		return init != nil && fc.isElapsed(init, depth+1)
	}
	return false
}

func (fc *fileCtx) underFloor(e ast.Expr) (folded, bool) {
	f, ok := fc.fold(e, 0)
	if !ok || !f.numeric() {
		return folded{}, false
	}
	if constant.Sign(f.v) <= 0 || !constant.Compare(f.v, token.LSS, constant.MakeInt64(int64(floor))) {
		return folded{}, false
	}
	return f, true
}
