// Package repouse reports the packages that take the port vcs.Repo whole and
// use three of its methods or fewer: such a package declares its own small
// interface of the methods it uses, as internal/evidence does, and takes that.
//
// A package takes the port when a non-test file of it mentions the type
// anywhere but the result list of a function declaration or function literal,
// which makes or returns one: a parameter, a struct field, an interface
// embedding, a variable, or the result of a function-typed parameter or field
// (an opener the package is handed). A package that takes none is not checked,
// and neither is the port's own package or anything under it.
//
// What a package uses is counted from syntax alone, with no type checking, so
// this is a check, not a proof. Counted are the port's methods called on a
// name bound to the port in the same function declaration, closures included,
// or on a struct field the package declares with the port's type, and, where
// such a value or an opener of one is handed on (as an argument, as a keyed
// field of a struct literal, or returned as another interface), the methods of
// the type it is handed to: every method when another package takes the port
// whole, since that package is checked on its own. A use the rule cannot
// follow counts nothing, and the finding names its place.
package repouse

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Enough is the fewest of the port's methods a package uses to keep taking
// the port whole.
const Enough = 4

// portPkg and portType name the port: the type Repo of the module's package
// internal/vcs.
const (
	portPkg  = "internal/vcs"
	portType = "Repo"
)

// Finding is one package that takes the port for fewer than Enough methods.
type Finding struct {
	Dir     string // package directory, relative to the module, slash-separated
	Message string
}

// The kinds of value the rule follows.
const (
	none   = iota
	port   // a value of the port's type
	opener // a function whose first result is one
)

// file is one parsed non-test file with the packages its imports name.
type file struct {
	name    string
	ast     *ast.File
	imports map[string]string // local name -> directory in the module, or "" outside it
}

// decl is a type or function declaration with the file that holds it.
type decl struct {
	typ *ast.TypeSpec
	fn  *ast.FuncDecl
	f   *file
}

// pack is what one package's non-test files declare.
type pack struct {
	dir     string
	name    string
	files   []*file
	types   map[string]decl
	funcs   map[string]decl   // package functions
	methods map[string][]decl // methods, by name
	fields  map[string]int    // struct field name -> port or opener
	vars    map[string]int    // package variable -> port or opener
}

// shape is what a type expression comes to: the port, an interface with the
// port's methods it holds, or neither; fn says it is a function type whose
// first result is that.
type shape struct {
	fn      bool
	port    bool
	iface   bool
	methods []string
}

// checker holds the module's packages and the port's methods.
type checker struct {
	fset    *token.FileSet
	packs   map[string]*pack
	methods map[string]bool
}

// Check reports, sorted by directory, each package of files that takes the
// port and uses fewer than Enough of its methods, one finding a package.
// files maps a package directory, relative to root, to its file names; module
// is the module's path; allow maps a package directory to the reason it may
// stay as it is. A module with no port has no findings.
func Check(root, module string, files map[string][]string, allow map[string]string) ([]Finding, error) {
	c, err := load(root, module, files)
	if c == nil || err != nil {
		return nil, err
	}
	var out []Finding
	for _, dir := range slices.Sorted(maps.Keys(c.packs)) {
		if dir == portPkg || strings.HasPrefix(dir, portPkg+"/") {
			continue
		}
		if _, ok := allow[dir]; ok {
			continue
		}
		if msg := c.verdict(c.packs[dir]); msg != "" {
			out = append(out, Finding{dir, msg})
		}
	}
	return out, nil
}

// load parses the module's packages and reads the port's methods. It returns
// nil when the module has no port.
func load(root, module string, files map[string][]string) (*checker, error) {
	c := &checker{fset: token.NewFileSet(), packs: map[string]*pack{}, methods: map[string]bool{}}
	for dir, names := range files {
		p, err := c.parse(root, dir, names)
		if err != nil {
			return nil, err
		}
		if len(p.files) > 0 {
			c.packs[dir] = p
		}
	}
	for _, p := range c.packs {
		for _, f := range p.files {
			if err := c.readImports(module, f); err != nil {
				return nil, err
			}
		}
	}
	home := c.packs[portPkg]
	if home == nil {
		return nil, nil
	}
	d, ok := home.types[portType]
	if !ok {
		return nil, nil
	}
	it, ok := d.typ.Type.(*ast.InterfaceType)
	if !ok {
		return nil, nil
	}
	for _, m := range it.Methods.List {
		for _, id := range m.Names {
			c.methods[id.Name] = true
		}
	}
	for _, p := range c.packs {
		c.readFields(p)
	}
	return c, nil
}

// parse reads the non-test files of the package in dir and indexes what they
// declare.
func (c *checker) parse(root, dir string, names []string) (*pack, error) {
	p := &pack{dir: dir, types: map[string]decl{}, funcs: map[string]decl{}, methods: map[string][]decl{}, fields: map[string]int{}, vars: map[string]int{}}
	for _, name := range slices.Sorted(slices.Values(names)) {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(c.fset, filepath.Join(root, filepath.FromSlash(dir), name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		f := &file{name: name, ast: af}
		p.name = af.Name.Name
		p.files = append(p.files, f)
		for _, d := range af.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					p.funcs[d.Name.Name] = decl{fn: d, f: f}
				} else {
					p.methods[d.Name.Name] = append(p.methods[d.Name.Name], decl{fn: d, f: f})
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if ts, ok := s.(*ast.TypeSpec); ok {
						p.types[ts.Name.Name] = decl{typ: ts, f: f}
					}
				}
			}
		}
	}
	return p, nil
}

// readImports maps each local import name of f to the package's directory in
// the module, or to "" for a package outside it.
func (c *checker) readImports(module string, f *file) error {
	f.imports = map[string]string{}
	for _, imp := range f.ast.Imports {
		ip, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return err
		}
		dir, local := "", path.Base(ip)
		if rel, ok := strings.CutPrefix(ip, module+"/"); ok {
			dir = rel
		} else if ip == module {
			dir = "."
		}
		if p := c.packs[dir]; p != nil {
			local = p.name
		}
		if imp.Name != nil {
			local = imp.Name.Name
		}
		if local != "_" && local != "." {
			f.imports[local] = dir
		}
	}
	return nil
}

// readFields records the struct fields and package variables p declares with
// the port's type or an opener's.
func (c *checker) readFields(p *pack) {
	for _, d := range p.types {
		st, ok := d.typ.Type.(*ast.StructType)
		if !ok {
			continue
		}
		for _, fl := range st.Fields.List {
			if k := c.resolve(p, d.f, fl.Type, 0).kind(); k != none {
				for _, id := range fl.Names {
					p.fields[id.Name] = k
				}
			}
		}
	}
	for _, f := range p.files {
		for _, d := range f.ast.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				if vs.Type == nil {
					continue
				}
				if k := c.resolve(p, f, vs.Type, 0).kind(); k != none {
					for _, id := range vs.Names {
						p.vars[id.Name] = k
					}
				}
			}
		}
	}
}

// kind says which value a type of shape s holds.
func (s shape) kind() int {
	switch {
	case !s.port:
		return none
	case s.fn:
		return opener
	}
	return port
}

// isPort reports whether e, in file f of package p, spells the port's type.
func (c *checker) isPort(p *pack, f *file, e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.Ident:
		return p.dir == portPkg && v.Name == portType
	case *ast.SelectorExpr:
		id, ok := v.X.(*ast.Ident)
		return ok && v.Sel.Name == portType && f.imports[id.Name] == portPkg
	}
	return false
}

// resolve returns the shape of the type expression e in file f of package p,
// following named types through the module.
func (c *checker) resolve(p *pack, f *file, e ast.Expr, depth int) shape {
	if depth > 8 || e == nil {
		return shape{}
	}
	if c.isPort(p, f, e) {
		return shape{port: true}
	}
	switch v := e.(type) {
	case *ast.ParenExpr:
		return c.resolve(p, f, v.X, depth+1)
	case *ast.FuncType:
		if v.Results == nil || len(v.Results.List) == 0 {
			return shape{}
		}
		s := c.resolve(p, f, v.Results.List[0].Type, depth+1)
		if s.fn || (!s.port && !s.iface) {
			return shape{}
		}
		s.fn = true
		return s
	case *ast.InterfaceType:
		seen := map[string]bool{}
		for _, m := range v.Methods.List {
			for _, id := range m.Names {
				seen[id.Name] = c.methods[id.Name]
			}
			if len(m.Names) > 0 {
				continue
			}
			in := c.resolve(p, f, m.Type, depth+1)
			if in.port {
				maps.Copy(seen, c.methods)
			}
			for _, name := range in.methods {
				seen[name] = true
			}
		}
		s := shape{iface: true}
		for name, ok := range seen {
			if ok {
				s.methods = append(s.methods, name)
			}
		}
		slices.Sort(s.methods)
		return s
	case *ast.Ident:
		if d, ok := p.types[v.Name]; ok {
			return c.resolve(p, d.f, d.typ.Type, depth+1)
		}
	case *ast.SelectorExpr:
		if q, name := c.named(f, v); q != nil {
			if d, ok := q.types[name]; ok {
				return c.resolve(q, d.f, d.typ.Type, depth+1)
			}
		}
	}
	return shape{}
}

// named returns the package of the module and the name that the qualified
// identifier e of file f refers to, nil when it names no such package.
func (c *checker) named(f *file, e *ast.SelectorExpr) (*pack, string) {
	id, ok := e.X.(*ast.Ident)
	if !ok {
		return nil, ""
	}
	dir, ok := f.imports[id.Name]
	if !ok || dir == "" {
		return nil, ""
	}
	return c.packs[dir], e.Sel.Name
}

// place is a position in a package's files, ordered by file then line.
type place struct {
	file string
	line int
}

func (c *checker) place(f *file, n ast.Node) place {
	return place{f.name, c.fset.Position(n.Pos()).Line}
}

func first(ps []place) place {
	return slices.MinFunc(ps, func(a, b place) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})
}

// tally is what the rule finds in one package.
type tally struct {
	takes   []place
	untold  []place // uses the rule cannot follow
	counted map[string]bool
}

// count reads p: where it takes the port and which of its methods it uses.
func (c *checker) count(p *pack) *tally {
	t := &tally{counted: map[string]bool{}}
	for _, f := range p.files {
		c.takes(p, f, t)
	}
	if len(t.takes) == 0 {
		return t
	}
	for _, f := range p.files {
		for _, d := range f.ast.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				(&scope{c: c, p: p, f: f, fn: fn, t: t}).read()
			}
		}
	}
	return t
}

// verdict returns the finding's message for p, or "" when p takes no port or
// uses Enough of its methods.
func (c *checker) verdict(p *pack) string {
	t := c.count(p)
	if len(t.takes) == 0 || len(t.counted) >= Enough {
		return ""
	}
	names := slices.Sorted(maps.Keys(t.counted))
	at := first(t.takes)
	msg := fmt.Sprintf("%s:%d takes vcs.Repo and uses %d of its %d methods", at.file, at.line, len(names), len(c.methods))
	if len(names) > 0 {
		msg += " (" + strings.Join(names, ", ") + ")"
	}
	msg += "; declare an interface of those methods in this package and take that instead"
	if len(t.untold) > 0 {
		u := first(t.untold)
		msg += fmt.Sprintf("; the rule cannot tell what %s:%d does with it, and counts nothing there", u.file, u.line)
	}
	return msg
}

// walk visits every node under root with its ancestors, outermost first.
func walk(root ast.Node, visit func(n ast.Node, up []ast.Node)) {
	var up []ast.Node
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			up = up[:len(up)-1]
			return false
		}
		visit(n, up)
		up = append(up, n)
		return true
	})
}

// takes records each mention of the port's type in f that takes one, and each
// embedding of it, whose values the rule does not track.
func (c *checker) takes(p *pack, f *file, t *tally) {
	walk(f.ast, func(n ast.Node, up []ast.Node) {
		e, ok := n.(ast.Expr)
		if !ok || !c.isPort(p, f, e) {
			return
		}
		chain := append(append([]ast.Node(nil), up...), n)
		for i := len(up) - 1; i > 0; i-- {
			ft, ok := up[i].(*ast.FuncType)
			if !ok {
				continue
			}
			if ft.Results == nil || chain[i+1] != ast.Node(ft.Results) {
				break // a parameter: a take
			}
			switch up[i-1].(type) {
			case *ast.FuncDecl, *ast.FuncLit:
				return // the function makes or returns one
			}
		}
		t.takes = append(t.takes, c.place(f, n))
		if len(up) < 3 {
			return
		}
		if fl, ok := up[len(up)-1].(*ast.Field); ok && len(fl.Names) == 0 {
			switch up[len(up)-3].(type) {
			case *ast.StructType, *ast.InterfaceType:
				t.untold = append(t.untold, c.place(f, n))
			}
		}
	})
}

// scope reads one function declaration, closures included.
type scope struct {
	c     *checker
	p     *pack
	f     *file
	fn    *ast.FuncDecl
	t     *tally
	bound map[string]int // name -> port or opener
}

// read binds the function's names and then counts each use of a bound value.
func (x *scope) read() {
	x.bound = map[string]int{}
	maps.Copy(x.bound, x.p.vars)
	ast.Inspect(x.fn, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncType:
			x.bindFields(v.Params)
			x.bindFields(v.Results)
		case *ast.ValueSpec:
			if k := x.c.resolve(x.p, x.f, v.Type, 0).kind(); k != none {
				for _, id := range v.Names {
					x.bound[id.Name] = k
				}
			}
		}
		return true
	})
	for changed := true; changed; {
		changed = false
		bind := func(lhs, rhs []ast.Expr) {
			for i, r := range rhs {
				if len(lhs) != len(rhs) && i > 0 {
					break
				}
				id, ok := lhs[i].(*ast.Ident)
				if !ok || id.Name == "_" || x.bound[id.Name] != none {
					continue
				}
				if k := x.kind(r); k != none {
					x.bound[id.Name] = k
					changed = true
				}
			}
		}
		ast.Inspect(x.fn.Body, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.AssignStmt:
				bind(v.Lhs, v.Rhs)
			case *ast.ValueSpec:
				if v.Type == nil && len(v.Values) > 0 {
					lhs := make([]ast.Expr, len(v.Names))
					for i, id := range v.Names {
						lhs[i] = id
					}
					bind(lhs, v.Values)
				}
			}
			return true
		})
	}
	walk(x.fn.Body, func(n ast.Node, up []ast.Node) {
		e, ok := n.(ast.Expr)
		if !ok || len(up) == 0 {
			return
		}
		if _, ok := e.(*ast.ParenExpr); ok {
			return
		}
		if k := x.kind(e); k != none {
			x.use(e, k, up)
		}
	})
}

func (x *scope) bindFields(fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, f := range fl.List {
		if k := x.c.resolve(x.p, x.f, f.Type, 0).kind(); k != none {
			for _, id := range f.Names {
				x.bound[id.Name] = k
			}
		}
	}
}

// returnsPort reports whether the function d declares the port as its first
// result.
func (c *checker) returnsPort(q *pack, d decl) bool {
	return d.fn != nil && c.resolve(q, d.f, d.fn.Type, 0).kind() == opener
}

// kind says whether the expression e is a value of the port, an opener of
// one, or neither.
func (x *scope) kind(e ast.Expr) int {
	switch v := e.(type) {
	case *ast.ParenExpr:
		return x.kind(v.X)
	case *ast.Ident:
		if k := x.bound[v.Name]; k != none {
			return k
		}
		if d, ok := x.p.funcs[v.Name]; ok && x.c.returnsPort(x.p, d) {
			return opener
		}
	case *ast.SelectorExpr:
		if id, ok := v.X.(*ast.Ident); ok && x.bound[id.Name] == none && x.imported(id.Name) {
			if q, name := x.c.named(x.f, v); q != nil && x.c.returnsPort(q, q.funcs[name]) {
				return opener
			}
			return none
		}
		if k := x.p.fields[v.Sel.Name]; k != none {
			return k
		}
		if ms := x.p.methods[v.Sel.Name]; len(ms) == 1 && x.c.returnsPort(x.p, ms[0]) {
			return opener
		}
	case *ast.CallExpr:
		if x.kind(v.Fun) == opener {
			return port
		}
	case *ast.FuncLit:
		return x.c.resolve(x.p, x.f, v.Type, 0).kind()
	}
	return none
}

// imported reports whether name is a local import name of the file.
func (x *scope) imported(name string) bool {
	_, ok := x.f.imports[name]
	return ok
}

func (x *scope) untold(n ast.Node) { x.t.untold = append(x.t.untold, x.c.place(x.f, n)) }

// use counts what the value e of kind k, met under the ancestors up, is used
// for.
func (x *scope) use(e ast.Expr, k int, up []ast.Node) {
	var n ast.Node = e
	i := len(up) - 1
	for ; i > 0; i-- {
		if _, ok := up[i].(*ast.ParenExpr); !ok {
			break
		}
		n = up[i]
	}
	switch v := up[i].(type) {
	case *ast.SelectorExpr:
		if v.X == n && k == port && x.c.methods[v.Sel.Name] {
			x.t.counted[v.Sel.Name] = true
		}
	case *ast.Field, *ast.TypeAssertExpr, *ast.BinaryExpr, *ast.ExprStmt, *ast.ValueSpec, *ast.RangeStmt:
		// a name declared, an assertion, a comparison: nothing is counted
	case *ast.KeyValueExpr:
		lit, ok := up[i-1].(*ast.CompositeLit)
		key, isName := v.Key.(*ast.Ident)
		if v.Value != n {
			return // a field's name
		}
		if !ok || !isName {
			x.untold(n)
			return
		}
		x.handField(lit, key.Name, k, n)
	case *ast.AssignStmt:
		x.assigned(v, n, k)
	case *ast.CallExpr:
		if v.Fun == n {
			return // an opener called: the call is the value
		}
		for j, a := range v.Args {
			if a == n {
				x.handArg(v, j, k, n)
			}
		}
	case *ast.ReturnStmt:
		x.returned(v, n, k, up[:i])
	default:
		x.untold(n)
	}
}

// assigned reads an assignment whose one side is the value n: a name bound,
// or one of the package's own fields of that kind, counts nothing.
func (x *scope) assigned(a *ast.AssignStmt, n ast.Node, k int) {
	for j, r := range a.Rhs {
		if r != n {
			continue
		}
		if len(a.Lhs) != len(a.Rhs) {
			j = 0
		}
		switch l := a.Lhs[j].(type) {
		case *ast.Ident:
			return
		case *ast.SelectorExpr:
			if x.p.fields[l.Sel.Name] == k {
				return
			}
		}
		x.untold(n)
	}
}

// returned reads a return of the value n: the result type of the nearest
// function around it is what it is handed to.
func (x *scope) returned(r *ast.ReturnStmt, n ast.Node, k int, up []ast.Node) {
	ft := x.fn.Type
	for i := len(up) - 1; i >= 0; i-- {
		if lit, ok := up[i].(*ast.FuncLit); ok {
			ft = lit.Type
			break
		}
	}
	if ft.Results == nil {
		x.untold(n)
		return
	}
	types := fieldTypes(ft.Results)
	at := 0
	if len(r.Results) > 1 {
		for j, e := range r.Results {
			if e == n {
				at = j
			}
		}
	}
	if at >= len(types) {
		x.untold(n)
		return
	}
	x.hand(k, x.c.resolve(x.p, x.f, types[at], 0), true, n)
}

// fieldTypes returns the type of each parameter or result of fl, one a name.
func fieldTypes(fl *ast.FieldList) []ast.Expr {
	var out []ast.Expr
	for _, f := range fl.List {
		for range max(1, len(f.Names)) {
			out = append(out, f.Type)
		}
	}
	return out
}

// hand counts a value of kind k handed to a type of shape s: every method of
// the port when another package takes it whole, nothing more when this
// package does, and an interface's methods otherwise.
func (x *scope) hand(k int, s shape, same bool, n ast.Node) {
	switch {
	case (k == opener) != s.fn, !s.port && len(s.methods) == 0:
		x.untold(n)
	case s.port && !same:
		maps.Copy(x.t.counted, x.c.methods)
	case !s.port:
		for _, name := range s.methods {
			x.t.counted[name] = true
		}
	}
}

// handArg counts the value n passed as argument at of call: the parameter's
// type in a function of the module or a method of this package, or the type
// of a conversion.
func (x *scope) handArg(call *ast.CallExpr, at, k int, n ast.Node) {
	var d decl
	q := x.p
	fun := call.Fun
	switch v := fun.(type) {
	case *ast.Ident:
		if x.bound[v.Name] == none {
			d = q.funcs[v.Name]
		}
	case *ast.SelectorExpr:
		if id, ok := v.X.(*ast.Ident); ok && x.bound[id.Name] == none && x.imported(id.Name) {
			if q, _ = x.c.named(x.f, v); q != nil {
				d = q.funcs[v.Sel.Name]
			}
		} else if ms := q.methods[v.Sel.Name]; len(ms) == 1 {
			d = ms[0]
		}
	}
	if q == nil {
		x.untold(n)
		return
	}
	if d.fn == nil {
		if len(call.Args) == 1 {
			x.hand(k, x.c.resolve(x.p, x.f, fun, 0), q == x.p, n) // a conversion, when fun names a type
			return
		}
		x.untold(n)
		return
	}
	types := fieldTypes(d.fn.Type.Params)
	last := len(types) - 1
	if last < 0 {
		x.untold(n)
		return
	}
	t := types[min(at, last)]
	if el, ok := t.(*ast.Ellipsis); ok {
		t = el.Elt
	} else if at > last {
		x.untold(n)
		return
	}
	x.hand(k, x.c.resolve(q, d.f, t, 0), q == x.p, n)
}

// handField counts the value n set as the field named key of the struct
// literal lit.
func (x *scope) handField(lit *ast.CompositeLit, key string, k int, n ast.Node) {
	q, f, e := x.p, x.f, lit.Type
	for depth := 0; depth < 8 && e != nil; depth++ {
		var d decl
		switch v := e.(type) {
		case *ast.Ident:
			d = q.types[v.Name]
		case *ast.SelectorExpr:
			var name string
			if q, name = x.c.named(f, v); q != nil {
				d = q.types[name]
			}
		}
		if d.typ == nil {
			break
		}
		f, e = d.f, d.typ.Type
		st, ok := e.(*ast.StructType)
		if !ok {
			continue
		}
		for _, fl := range st.Fields.List {
			for _, id := range fl.Names {
				if id.Name == key {
					x.hand(k, x.c.resolve(q, f, fl.Type, 0), q == x.p, n)
					return
				}
			}
		}
		break
	}
	x.untold(n)
}
