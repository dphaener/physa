// Package publicapi reports every exported identifier of a public package
// that refers to a type from an internal/ package: a program outside the
// module can read such a type but cannot name or build it, and the internal
// package becomes part of the public contract. The public package gives
// itself its own type instead and converts at its edge.
//
// An import is internal when a path element of it is "internal". An import
// alone is never reported, and neither is one used only inside function
// bodies; a dot import of an internal package is, since its names read as
// the package's own. Read are the exported API's types: an exported type's
// exported fields, embedded types, interface methods, what it is declared as
// or aliased to, and its type parameters' constraints; the parameters,
// results and constraints of exported functions and of exported methods on
// exported types; and the declared types of exported variables and
// constants. An exported variable or constant with no declared type whose
// value names an internal package is reported too, since syntax alone cannot
// tell what the value's type is. A type declared unexported in the same
// package that the API reaches is followed to its exported fields, embedded
// types and exported methods, which the API shows through it.
//
// Like the other rules of codecheck it reads syntax alone, with no type
// checking, so it is a check, not a proof.
package publicapi

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Finding is one exported identifier, or one dot import, that shows an
// internal type.
type Finding struct {
	Dir     string // package directory, relative to the module, slash-separated
	Message string
}

// file is one parsed non-test file with its internal imports.
type file struct {
	name    string
	ast     *ast.File
	imports map[string]string // local name -> import path, internal imports only
}

// local is a type the package declares, with the file that holds it.
type local struct {
	spec *ast.TypeSpec
	f    *file
}

// method is a method the package declares, with the file that holds it.
type method struct {
	fn *ast.FuncDecl
	f  *file
}

// found is one finding before it is sorted.
type found struct {
	file string
	line int
	msg  string
}

// checker holds what the package declares and what the rule found in it.
type checker struct {
	root, module string
	fset         *token.FileSet
	types        map[string]local
	methods      map[string][]method // by the receiver's type name
	names        map[string]string   // import path -> package name
	seen         map[string]bool     // findings already made
	out          []found
}

// CheckPublic runs Check on each public package in files, which maps a
// package's directory, relative to root and slash-separated, to its Go files.
// The public packages are client and every package under it. Findings come
// by directory, then as Check gives them.
func CheckPublic(root, module string, files map[string][]string) ([]Finding, error) {
	var out []Finding
	for _, dir := range slices.Sorted(maps.Keys(files)) {
		if dir != "client" && !strings.HasPrefix(dir, "client/") {
			continue
		}
		found, err := Check(root, module, dir, files[dir])
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	return out, nil
}

// Check reports, sorted by file and line, each exported identifier of the
// package in dir that refers to a type from an internal package, one finding
// per identifier and internal type, and each dot import of an internal
// package. root is the module's directory, module its path, dir the
// package's directory relative to root and files its Go files; test files
// are skipped. A file that does not parse is an error.
func Check(root, module, dir string, files []string) ([]Finding, error) {
	c := &checker{root: root, module: module, fset: token.NewFileSet(), types: map[string]local{}, methods: map[string][]method{}, names: map[string]string{}, seen: map[string]bool{}}
	var parsed []*file
	for _, name := range slices.Sorted(slices.Values(files)) {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(c.fset, filepath.Join(root, filepath.FromSlash(dir), name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		f := &file{name: name, ast: af}
		if err := c.readImports(f); err != nil {
			return nil, err
		}
		parsed = append(parsed, f)
		for _, d := range af.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv != nil && len(d.Recv.List) == 1 {
					base, _ := receiver(d.Recv.List[0].Type)
					c.methods[base] = append(c.methods[base], method{d, f})
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if ts, ok := s.(*ast.TypeSpec); ok {
						c.types[ts.Name.Name] = local{ts, f}
					}
				}
			}
		}
	}
	for _, f := range parsed {
		c.readFile(f)
	}
	slices.SortFunc(c.out, func(a, b found) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line), cmp.Compare(a.msg, b.msg))
	})
	out := make([]Finding, 0, len(c.out))
	for _, x := range c.out {
		out = append(out, Finding{dir, x.msg})
	}
	return out, nil
}

// internal reports whether the import path ip has a path element "internal".
func internal(ip string) bool {
	return slices.Contains(strings.Split(ip, "/"), "internal")
}

// readImports records f's internal imports by local name and reports each
// dot import of one.
func (c *checker) readImports(f *file) error {
	f.imports = map[string]string{}
	for _, imp := range f.ast.Imports {
		ip, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return err
		}
		if !internal(ip) {
			continue
		}
		local := ""
		if imp.Name != nil {
			local = imp.Name.Name
		}
		switch local {
		case "_":
			continue
		case ".":
			c.add(f, imp, "dot\x00"+f.name+"\x00"+ip, fmt.Sprintf("dot-imports %s, an internal package, so its types read as the package's own; import it by name, give the package its own types and convert at its edge", ip))
			continue
		case "":
			local = c.packageName(ip)
		}
		f.imports[local] = ip
	}
	return nil
}

// packageName returns the name the package at import path ip declares, read
// from its package clause when it is in the module, else the path's last
// element.
func (c *checker) packageName(ip string) string {
	if name, ok := c.names[ip]; ok {
		return name
	}
	name := path.Base(ip)
	if rel, ok := strings.CutPrefix(ip, c.module+"/"); ok {
		dir := filepath.Join(c.root, filepath.FromSlash(rel))
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			n := e.Name()
			if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
				continue
			}
			if af, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, n), nil, parser.PackageClauseOnly); err == nil {
				name = af.Name.Name
				break
			}
		}
	}
	c.names[ip] = name
	return name
}

// add records one finding at node n of f, once per key.
func (c *checker) add(f *file, n ast.Node, key, msg string) {
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	line := c.fset.Position(n.Pos()).Line
	c.out = append(c.out, found{f.name, line, fmt.Sprintf("%s:%d: %s", f.name, line, msg)})
}

// readFile reads the exported API f declares.
func (c *checker) readFile(f *file) {
	for _, d := range f.ast.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			c.readFunc(f, d)
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, s := range d.Specs {
					if ts := s.(*ast.TypeSpec); ts.Name.IsExported() {
						c.readType(f, ts)
					}
				}
			case token.VAR, token.CONST:
				c.readValues(f, d)
			}
		}
	}
}

// readType reads the exported type ts: its constraints and what it holds.
func (c *checker) readType(f *file, ts *ast.TypeSpec) {
	params := typeParams(ts.TypeParams)
	c.readConstraints(f, ts.Name.Name, ts.TypeParams)
	for _, p := range parts(ts.Name.Name, ts.Type, ts.Name) {
		c.start(f, p.at, p.label).walk(f, p.expr, params, "")
	}
}

// readFunc reads an exported function, or an exported method of an exported
// type: its constraints, parameters and results, never its body.
func (c *checker) readFunc(f *file, fn *ast.FuncDecl) {
	if !fn.Name.IsExported() {
		return
	}
	label, params := fn.Name.Name, map[string]bool{}
	if fn.Recv != nil {
		if len(fn.Recv.List) != 1 {
			return
		}
		base, rp := receiver(fn.Recv.List[0].Type)
		if !ast.IsExported(base) {
			return
		}
		label, params = base+"."+label, rp
	}
	for name := range typeParams(fn.Type.TypeParams) {
		params[name] = true
	}
	c.readConstraints(f, label, fn.Type.TypeParams)
	c.start(f, fn.Name, label).signature(f, fn.Type, params, "")
}

// readConstraints reads the type parameters' constraints of the exported
// identifier label, each reported as label[P].
func (c *checker) readConstraints(f *file, label string, tp *ast.FieldList) {
	if tp == nil {
		return
	}
	params := typeParams(tp)
	for _, fl := range tp.List {
		for _, id := range fl.Names {
			c.start(f, id, label+"["+id.Name+"]").walk(f, fl.Type, params, "")
		}
	}
}

// readValues reads the exported variables and constants of d: a declared
// type, or else a value naming an internal package. A constant with neither
// repeats the spec before it.
func (c *checker) readValues(f *file, d *ast.GenDecl) {
	var typ ast.Expr
	var values []ast.Expr
	for _, s := range d.Specs {
		vs := s.(*ast.ValueSpec)
		if vs.Type != nil || len(vs.Values) > 0 || d.Tok == token.VAR {
			typ, values = vs.Type, vs.Values
		}
		for _, id := range vs.Names {
			if !id.IsExported() {
				continue
			}
			if typ != nil {
				c.start(f, id, id.Name).walk(f, typ, nil, "")
				continue
			}
			for _, v := range values {
				c.untyped(f, id, v)
			}
		}
	}
}

// untyped reports each internal package the value v of the exported
// identifier id names.
func (c *checker) untyped(f *file, id *ast.Ident, v ast.Expr) {
	ast.Inspect(v, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if ip, ok := f.imports[x.Name]; ok {
			name := x.Name + "." + sel.Sel.Name
			c.add(f, id, id.Name+"\x00"+name+"\x00"+ip, fmt.Sprintf("%s has no declared type and its value names %s from %s, an internal package; declare its type, one of the package's own", id.Name, name, ip))
		}
		return true
	})
}

// part is one member of a type declaration the rule reads on its own: a
// field, an embedded type, an interface method, or the whole declaration.
type part struct {
	label string
	at    ast.Node
	expr  ast.Expr
}

// parts splits the type t declared as name into the members it shows: the
// exported fields and the embedded types of a struct, the exported methods
// and the embedded types of an interface, or else t as a whole.
func parts(name string, t ast.Expr, at ast.Node) []part {
	var list *ast.FieldList
	switch v := t.(type) {
	case *ast.StructType:
		list = v.Fields
	case *ast.InterfaceType:
		list = v.Methods
	default:
		return []part{{name, at, t}}
	}
	var out []part
	for _, fl := range list.List {
		if len(fl.Names) == 0 {
			label := name
			if base := embedded(fl.Type); base != "" {
				label += "." + base
			}
			out = append(out, part{label, fl.Type, fl.Type})
		}
		for _, id := range fl.Names {
			if id.IsExported() {
				out = append(out, part{name + "." + id.Name, id, fl.Type})
			}
		}
	}
	return out
}

// embedded returns the name of an embedded type, "" for a constraint's term.
func embedded(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.StarExpr:
		return embedded(v.X)
	case *ast.IndexExpr:
		return embedded(v.X)
	case *ast.IndexListExpr:
		return embedded(v.X)
	case *ast.SelectorExpr:
		return v.Sel.Name
	case *ast.Ident:
		return v.Name
	}
	return ""
}

// receiver returns the type name of a method's receiver and its type
// parameters.
func receiver(e ast.Expr) (string, map[string]bool) {
	params := map[string]bool{}
	for {
		switch v := e.(type) {
		case *ast.StarExpr:
			e = v.X
			continue
		case *ast.ParenExpr:
			e = v.X
			continue
		case *ast.IndexExpr:
			if id, ok := v.Index.(*ast.Ident); ok {
				params[id.Name] = true
			}
			e = v.X
			continue
		case *ast.IndexListExpr:
			for _, ix := range v.Indices {
				if id, ok := ix.(*ast.Ident); ok {
					params[id.Name] = true
				}
			}
			e = v.X
			continue
		case *ast.Ident:
			return v.Name, params
		}
		return "", params
	}
}

// typeParams returns the names of the type parameters tp declares.
func typeParams(tp *ast.FieldList) map[string]bool {
	out := map[string]bool{}
	if tp == nil {
		return out
	}
	for _, fl := range tp.List {
		for _, id := range fl.Names {
			out[id.Name] = true
		}
	}
	return out
}

// reach walks the types one exported identifier shows.
type reach struct {
	c     *checker
	f     *file    // the file the identifier is declared in
	at    ast.Node // where the identifier is declared
	label string
	seen  map[string]bool // unexported local types already followed
}

// start begins a walk of the types the exported identifier label, declared at
// at in f, shows.
func (c *checker) start(f *file, at ast.Node, label string) *reach {
	return &reach{c: c, f: f, at: at, label: label, seen: map[string]bool{}}
}

// walk reports each internal type the type expression e of file f refers to.
// params are the type parameters in scope; via names the member of an
// unexported local type e sits in, "" when e is the identifier's own.
func (r *reach) walk(f *file, e ast.Expr, params map[string]bool, via string) {
	switch v := e.(type) {
	case *ast.Ident:
		r.follow(v.Name, params)
	case *ast.SelectorExpr:
		x, ok := v.X.(*ast.Ident)
		if !ok {
			return
		}
		if ip, ok := f.imports[x.Name]; ok {
			r.report(x.Name+"."+v.Sel.Name, ip, via)
		}
	case *ast.ParenExpr:
		r.walk(f, v.X, params, via)
	case *ast.StarExpr:
		r.walk(f, v.X, params, via)
	case *ast.UnaryExpr:
		r.walk(f, v.X, params, via)
	case *ast.BinaryExpr:
		r.walk(f, v.X, params, via)
		r.walk(f, v.Y, params, via)
	case *ast.ArrayType:
		r.walk(f, v.Elt, params, via)
	case *ast.Ellipsis:
		r.walk(f, v.Elt, params, via)
	case *ast.MapType:
		r.walk(f, v.Key, params, via)
		r.walk(f, v.Value, params, via)
	case *ast.ChanType:
		r.walk(f, v.Value, params, via)
	case *ast.IndexExpr:
		r.walk(f, v.X, params, via)
		r.walk(f, v.Index, params, via)
	case *ast.IndexListExpr:
		r.walk(f, v.X, params, via)
		for _, ix := range v.Indices {
			r.walk(f, ix, params, via)
		}
	case *ast.FuncType:
		r.signature(f, v, params, via)
	case *ast.StructType, *ast.InterfaceType:
		for _, p := range parts("", v, nil) {
			r.walk(f, p.expr, params, via)
		}
	}
}

// signature walks the parameters and results of the function type ft.
func (r *reach) signature(f *file, ft *ast.FuncType, params map[string]bool, via string) {
	for _, list := range []*ast.FieldList{ft.Params, ft.Results} {
		if list == nil {
			continue
		}
		for _, fl := range list.List {
			r.walk(f, fl.Type, params, via)
		}
	}
}

// follow walks the unexported local type name to its exported members and
// exported methods. An exported local type is read on its own, a type
// parameter is none of the package's types, and a type already followed is
// not followed again.
func (r *reach) follow(name string, params map[string]bool) {
	d, ok := r.c.types[name]
	if params[name] || !ok || ast.IsExported(name) || r.seen[name] {
		return
	}
	r.seen[name] = true
	own := typeParams(d.spec.TypeParams)
	for _, p := range parts(name, d.spec.Type, nil) {
		r.walk(d.f, p.expr, own, p.label)
	}
	for _, m := range r.c.methods[name] {
		if m.fn.Name.IsExported() {
			_, rp := receiver(m.fn.Recv.List[0].Type)
			r.signature(m.f, m.fn.Type, rp, name+"."+m.fn.Name.Name)
		}
	}
}

// report records that the identifier refers to the internal type typ, as
// written, of the import path ip.
func (r *reach) report(typ, ip, via string) {
	if via != "" {
		via = ", through " + via
	}
	r.c.add(r.f, r.at, r.label+"\x00"+typ+"\x00"+ip, fmt.Sprintf("%s refers to %s from %s, an internal package%s; give the package its own type and convert at its edge", r.label, typ, ip, via))
}
