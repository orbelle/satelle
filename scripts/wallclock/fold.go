package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"path/filepath"
	"strings"
	"time"
)

const maxDepth = 64

var units = map[string]time.Duration{
	"Nanosecond":  time.Nanosecond,
	"Microsecond": time.Microsecond,
	"Millisecond": time.Millisecond,
	"Second":      time.Second,
	"Minute":      time.Minute,
	"Hour":        time.Hour,
}

type folded struct {
	v   constant.Value
	dur bool
}

func (f folded) numeric() bool {
	k := f.v.Kind()
	return k == constant.Int || k == constant.Float
}

func (f folded) String() string {
	if i, ok := constant.Int64Val(constant.ToInt(f.v)); ok {
		return time.Duration(i).String()
	}
	fl, _ := constant.Float64Val(f.v)
	return time.Duration(int64(fl)).String()
}

func (fc *fileCtx) fold(e ast.Expr, depth int) (folded, bool) {
	if depth > maxDepth {
		return folded{}, false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		v := constant.MakeFromLiteral(x.Value, x.Kind, 0)
		return folded{v: v}, v.Kind() != constant.Unknown
	case *ast.ParenExpr:
		return fc.fold(x.X, depth+1)
	case *ast.UnaryExpr:
		f, ok := fc.fold(x.X, depth+1)
		if !ok || !f.numeric() || (x.Op != token.SUB && x.Op != token.ADD) {
			return folded{}, false
		}
		return folded{v: constant.UnaryOp(x.Op, f.v, 0), dur: f.dur}, true
	case *ast.BinaryExpr:
		return fc.foldBinary(x, depth)
	case *ast.CallExpr:
		if len(x.Args) != 1 || !fc.isDurationType(x.Fun) {
			return folded{}, false
		}
		f, ok := fc.fold(x.Args[0], depth+1)
		if !ok || !f.numeric() {
			return folded{}, false
		}
		return folded{v: f.v, dur: true}, true
	case *ast.SelectorExpr:
		return fc.foldSelector(x, depth)
	case *ast.Ident:
		return fc.foldIdent(x, depth)
	}
	return folded{}, false
}

func (fc *fileCtx) foldBinary(x *ast.BinaryExpr, depth int) (folded, bool) {
	a, ok := fc.fold(x.X, depth+1)
	if !ok {
		return folded{}, false
	}
	b, ok := fc.fold(x.Y, depth+1)
	if !ok {
		return folded{}, false
	}
	op := x.Op
	switch {
	case a.v.Kind() == constant.String && b.v.Kind() == constant.String && op == token.ADD:
		return folded{v: constant.BinaryOp(a.v, op, b.v)}, true
	case !a.numeric() || !b.numeric():
		return folded{}, false
	}
	switch op {
	case token.ADD, token.SUB, token.MUL:
	case token.QUO:
		if constant.Sign(b.v) == 0 {
			return folded{}, false
		}
		if a.v.Kind() == constant.Int && b.v.Kind() == constant.Int {
			op = token.QUO_ASSIGN
		}
	default:
		return folded{}, false
	}
	return folded{v: constant.BinaryOp(a.v, op, b.v), dur: a.dur || b.dur}, true
}

func (fc *fileCtx) foldSelector(x *ast.SelectorExpr, depth int) (folded, bool) {
	pkg, ok := x.X.(*ast.Ident)
	if !ok || pkg.Obj != nil {
		return folded{}, false
	}
	importPath, ok := fc.imports[pkg.Name]
	if !ok {
		return folded{}, false
	}
	if importPath == "time" {
		u, ok := units[x.Sel.Name]
		return folded{v: constant.MakeInt64(int64(u)), dur: true}, ok
	}
	l := fc.l
	sub, ok := strings.CutPrefix(importPath, l.module)
	if !ok || (sub != "" && !strings.HasPrefix(sub, "/")) {
		return folded{}, false
	}
	di, err := l.load(filepath.Join(l.root, filepath.FromSlash(sub)))
	if err != nil {
		if l.err == nil {
			l.err = err
		}
		return folded{}, false
	}
	return di.constValue(x.Sel.Name, depth+1)
}

func (fc *fileCtx) foldIdent(x *ast.Ident, depth int) (folded, bool) {
	if x.Obj == nil {
		return fc.di.constValue(x.Name, depth+1)
	}
	if x.Obj.Kind != ast.Con && x.Obj.Kind != ast.Var {
		return folded{}, false
	}
	if vs, ok := x.Obj.Decl.(*ast.ValueSpec); ok && fc.di.specs[vs] {
		return fc.di.constValue(x.Name, depth+1)
	}
	if init := initialiser(x); init != nil {
		return fc.fold(init, depth+1)
	}
	return folded{}, false
}

func initialiser(x *ast.Ident) ast.Expr {
	switch d := x.Obj.Decl.(type) {
	case *ast.AssignStmt:
		if d.Tok != token.DEFINE || len(d.Lhs) != len(d.Rhs) {
			return nil
		}
		for i, l := range d.Lhs {
			if id, ok := l.(*ast.Ident); ok && id.Name == x.Name {
				return d.Rhs[i]
			}
		}
	case *ast.ValueSpec:
		if len(d.Names) != len(d.Values) {
			return nil
		}
		for i, n := range d.Names {
			if n.Name == x.Name {
				return d.Values[i]
			}
		}
	}
	return nil
}

func (di *dirInfo) constValue(name string, depth int) (folded, bool) {
	if f, ok := di.values[name]; ok {
		if f == nil {
			return folded{}, false
		}
		return *f, true
	}
	if di.resolving[name] || depth > maxDepth {
		return folded{}, false
	}
	di.resolving[name] = true
	var best *folded
	for _, def := range di.consts[name] {
		f, ok := def.file.fold(def.expr, depth+1)
		if !ok {
			continue
		}
		if best == nil {
			best = &f
			continue
		}
		if f.numeric() && best.numeric() && constant.Compare(f.v, token.LSS, best.v) {
			f.dur = f.dur || best.dur
			best = &f
		}
	}
	delete(di.resolving, name)
	di.values[name] = best
	if best == nil {
		return folded{}, false
	}
	return *best, true
}
