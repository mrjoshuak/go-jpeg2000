// Command unreadfields lists the struct fields of the library that nothing
// in the library reads. scripts/deadcode.sh runs it as a third pass, beside
// golang.org/x/tools/cmd/deadcode and scripts/unreferenced, for the same
// build configurations, and holds what the three find to one list.
//
// It exists because the first two look at nothing but functions. In December
// 2026, with every unreachable function gone, the library still built, for
// every tile of every decode, a tree of records nothing read; declared six
// types for boxes it does not parse; kept a parser state it set at each step
// and never consulted; and stored a marker segment's type, read it nowhere,
// and so applied one transform to a file that asked for another. A field
// that is written and never read is the same kind of thing as a function
// that is never called, and the last of those was a defect.
//
// It type-checks every package of the library without its tests and looks at
// every field of every struct type declared at package level. Each use of a
// field is a write or a read:
//
//   - a write is the field on the left of an assignment of any kind
//     (x.f = v, x.f += v, x.f++), an element stored through it (x.f[i] = v),
//     x.f = append(x.f, ...), and a composite literal that gives it a value,
//     by name or by position;
//   - anything else is a read.
//
// A struct used whole is a read of every field it has, and of every field
// those reach, because the code that takes it may look at any of them: a
// value compared with == or !=, a map key, and a value converted to an
// interface, which is what passing it to fmt, reflect, encoding/binary or
// errors does. One conversion is not counted, putting a value into a
// sync.Pool or returning one from its New: a pool hands back what it was
// given and looks at none of it, and counting it would hide every field of
// the block coders, which is where fields have gone unread before.
//
// A field with no read is reported, whether it is written or not.
//
// What it does not see:
//
//   - An exported field of an exported type of the root package is the public
//     API, read by callers, and is never reported.
//
//   - It is one level deep, as scripts/unreferenced is: a field read only by
//     code that is itself dead, or copied only into another field nothing
//     reads, counts as read.
//
//   - A read that has no effect (a length taken and dropped, a value copied
//     and overwritten) is a read.
//
//   - A slice that is another's memory. Storing through such a field is the
//     effect, and nothing needs to read the field again; the store is a
//     write here, so the field is reported. That one goes on
//     scripts/deadcode-known.txt as held, with what it aliases as the reason.
//
//   - A field only a test reads is reported, since the tests are not the
//     library. Held, with the test as the reason, if the test needs it.
//
//   - Fields of a struct type declared inside a function, or with no name.
//
//     go run ./scripts/unreadfields [-goarch arch] [-tags a,b] [-v]
//
// Run it with the repository root as the working directory. It prints one
// line for each finding, "<file>: <Type>.<field>", the form the other two
// passes use. With -v each line also says whether the field is written.
package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const rootPath = "github.com/mrjoshuak/go-jpeg2000"

// loader type-checks the library's packages from source, each once, and
// hands the standard library to the source importer.
type loader struct {
	ctx   *build.Context
	root  string
	fset  *token.FileSet
	std   types.Importer
	pkgs  map[string]*types.Package
	infos map[string]*types.Info
	files map[string][]*ast.File
	stack map[string]bool
}

func (l *loader) Import(path string) (*types.Package, error) {
	if path != rootPath && !strings.HasPrefix(path, rootPath+"/") {
		return l.std.Import(path)
	}
	if p, ok := l.pkgs[path]; ok {
		return p, nil
	}
	if l.stack[path] {
		return nil, fmt.Errorf("import cycle through %s", path)
	}
	l.stack[path] = true
	defer delete(l.stack, path)

	dir := filepath.Join(l.root, strings.TrimPrefix(strings.TrimPrefix(path, rootPath), "/"))
	bp, err := l.ctx.ImportDir(dir, 0)
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(l.fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	info := &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Types:      map[ast.Expr]types.TypeAndValue{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: l}
	p, err := conf.Check(path, l.fset, files, info)
	if err != nil {
		return nil, err
	}
	l.pkgs[path], l.infos[path], l.files[path] = p, info, files
	return p, nil
}

// libraryPackages returns the import path of every directory under root
// that holds Go files this build configuration compiles, leaving out the
// commands under scripts/, test data, and directories git does not track as
// part of the library.
func libraryPackages(ctx *build.Context, root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		name := d.Name()
		if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
			name == "testdata" || name == "reference") {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "scripts" {
			return filepath.SkipDir
		}
		bp, err := ctx.ImportDir(p, 0)
		if err != nil {
			if _, none := err.(*build.NoGoError); none {
				return nil
			}
			return err
		}
		if len(bp.GoFiles) == 0 || bp.Name == "main" {
			return nil
		}
		if rel == "." {
			out = append(out, rootPath)
		} else {
			out = append(out, rootPath+"/"+filepath.ToSlash(rel))
		}
		return nil
	})
	return out, err
}

// field is what is known of one field of a package-level struct type.
type field struct {
	owner  string // the type it is declared in
	pkg    string
	public bool // an exported field of an exported type of the root package
	reads  int
	writes int
}

// sweep holds the fields and marks their uses.
type sweep struct {
	fields map[*types.Var]*field
	seen   map[types.Type]int // types already marked as read whole: 1 shallowly, 2 deeply
	whole  []string           // the library's struct types marked so, for -v
}

// isLibrary reports whether a named type is declared in the library.
func isLibrary(t *types.Named) bool {
	p := t.Obj().Pkg()
	return p != nil && (p.Path() == rootPath || strings.HasPrefix(p.Path(), rootPath+"/"))
}

// readWhole marks every field of the struct types t holds as read, and
// every field those reach. deep says how far a look at the value can go:
// a comparison or a map key sees the struct itself and the structs and
// arrays laid out inside it, and reflection follows pointers, slices and
// maps as well.
func (s *sweep) readWhole(t types.Type, deep bool) {
	depth := 1
	if deep {
		depth = 2
	}
	if t == nil || s.seen[t] >= depth {
		return
	}
	s.seen[t] = depth
	switch u := t.(type) {
	case *types.Named:
		if _, ok := u.Underlying().(*types.Struct); ok {
			if !isLibrary(u) {
				return // another package's struct holds none of the library's fields by name
			}
			s.whole = append(s.whole, u.Obj().Pkg().Name()+"."+u.Obj().Name())
		}
		s.readWhole(u.Underlying(), deep)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			f := u.Field(i)
			if fi := s.fields[f.Origin()]; fi != nil {
				fi.reads++
			}
			s.readWhole(f.Type(), deep)
		}
	case *types.Array:
		s.readWhole(u.Elem(), deep)
	case *types.Pointer:
		if deep {
			s.readWhole(u.Elem(), deep)
		}
	case *types.Slice:
		if deep {
			s.readWhole(u.Elem(), deep)
		}
	case *types.Map:
		if deep {
			s.readWhole(u.Key(), deep)
			s.readWhole(u.Elem(), deep)
		}
	default:
		// An alias, where the type checker keeps them apart: what it names.
		if under := t.Underlying(); under != t {
			s.readWhole(under, deep)
		}
	}
}

// toInterface marks the type of a value that is being converted to an
// interface as read whole, unless it is an interface already.
func (s *sweep) toInterface(info *types.Info, e ast.Expr, target types.Type) {
	if e == nil || target == nil || !types.IsInterface(target) {
		return
	}
	tv, ok := info.Types[e]
	if !ok || tv.Type == nil || types.IsInterface(tv.Type) {
		return
	}
	if b, ok := tv.Type.(*types.Basic); ok && b.Kind() == types.UntypedNil {
		return
	}
	s.readWhole(tv.Type, true)
}

// isPoolCall reports whether call is a method of sync.Pool, which stores what
// it is given and looks at none of it.
func isPoolCall(info *types.Info, call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "sync" {
		return false
	}
	recv := fn.Type().(*types.Signature).Recv()
	if recv == nil {
		return false
	}
	t := recv.Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Name() == "Pool"
}

// isPoolNew reports whether lit is the function a sync.Pool is given as its
// New, in a composite literal or an assignment.
func isPoolNew(info *types.Info, stack []ast.Node, lit *ast.FuncLit) bool {
	isNew := func(e ast.Expr) bool {
		var id *ast.Ident
		switch x := e.(type) {
		case *ast.Ident:
			id = x
		case *ast.SelectorExpr:
			id = x.Sel
		default:
			return false
		}
		v, ok := info.Uses[id].(*types.Var)
		return ok && v.IsField() && v.Name() == "New" && v.Pkg() != nil && v.Pkg().Path() == "sync"
	}
	if len(stack) < 2 {
		return false
	}
	switch p := stack[len(stack)-2].(type) {
	case *ast.KeyValueExpr:
		return p.Value == lit && isNew(p.Key)
	case *ast.AssignStmt:
		for i, rhs := range p.Rhs {
			if rhs == lit && i < len(p.Lhs) && isNew(p.Lhs[i]) {
				return true
			}
		}
	}
	return false
}

// wholeUses walks one file and marks every struct that is compared, used as
// a map key, or converted to an interface.
func (s *sweep) wholeUses(info *types.Info, f *ast.File) {
	typeOf := func(e ast.Expr) types.Type {
		if tv, ok := info.Types[e]; ok {
			return tv.Type
		}
		return nil
	}
	var stack []ast.Node
	var results []*types.Tuple // result types of the enclosing functions
	var inPoolNew []bool
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			switch stack[len(stack)-1].(type) {
			case *ast.FuncDecl, *ast.FuncLit:
				results = results[:len(results)-1]
				inPoolNew = inPoolNew[:len(inPoolNew)-1]
			}
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		switch x := n.(type) {
		case *ast.FuncDecl:
			var res *types.Tuple
			if fn, ok := info.Defs[x.Name].(*types.Func); ok {
				res = fn.Type().(*types.Signature).Results()
			}
			results = append(results, res)
			inPoolNew = append(inPoolNew, false)
		case *ast.FuncLit:
			var res *types.Tuple
			if sig, ok := typeOf(x).(*types.Signature); ok {
				res = sig.Results()
			}
			results = append(results, res)
			inPoolNew = append(inPoolNew, isPoolNew(info, stack, x))
		case *ast.BinaryExpr:
			if x.Op == token.EQL || x.Op == token.NEQ {
				s.readWhole(typeOf(x.X), false)
				s.readWhole(typeOf(x.Y), false)
				// Comparing with an interface converts the other side.
				s.toInterface(info, x.X, typeOf(x.Y))
				s.toInterface(info, x.Y, typeOf(x.X))
			}
		case *ast.MapType:
			s.readWhole(typeOf(x.Key), false)
		case *ast.IndexExpr:
			if m, ok := typeOf(x.X).(*types.Map); ok {
				s.toInterface(info, x.Index, m.Key())
			} else if t := typeOf(x.X); t != nil {
				if m, ok := t.Underlying().(*types.Map); ok {
					s.toInterface(info, x.Index, m.Key())
				}
			}
		case *ast.CallExpr:
			if tv, ok := info.Types[x.Fun]; ok && tv.IsType() {
				// A conversion, T(v).
				if len(x.Args) == 1 {
					s.toInterface(info, x.Args[0], tv.Type)
				}
				break
			}
			if isPoolCall(info, x) {
				break
			}
			sig, _ := typeOf(x.Fun).(*types.Signature)
			if sig == nil {
				// A builtin. append and copy convert nothing a struct could
				// be read through, except append to a slice of interfaces.
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "append" && len(x.Args) > 1 && !x.Ellipsis.IsValid() {
					if sl, ok := typeOf(x.Args[0]).Underlying().(*types.Slice); ok {
						for _, a := range x.Args[1:] {
							s.toInterface(info, a, sl.Elem())
						}
					}
				}
				break
			}
			params := sig.Params()
			for i, a := range x.Args {
				var pt types.Type
				switch {
				case sig.Variadic() && i >= params.Len()-1:
					pt = params.At(params.Len() - 1).Type()
					if !x.Ellipsis.IsValid() {
						pt = pt.(*types.Slice).Elem()
					}
				case i < params.Len():
					pt = params.At(i).Type()
				}
				s.toInterface(info, a, pt)
			}
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i := range x.Lhs {
					s.toInterface(info, x.Rhs[i], typeOf(x.Lhs[i]))
				}
			}
		case *ast.ValueSpec:
			if x.Type != nil {
				for _, v := range x.Values {
					s.toInterface(info, v, typeOf(x.Type))
				}
			}
		case *ast.ReturnStmt:
			if len(inPoolNew) > 0 && inPoolNew[len(inPoolNew)-1] {
				break
			}
			if len(results) > 0 {
				if res := results[len(results)-1]; res != nil && res.Len() == len(x.Results) {
					for i, r := range x.Results {
						s.toInterface(info, r, res.At(i).Type())
					}
				}
			}
		case *ast.SendStmt:
			if ch, ok := typeOf(x.Chan).Underlying().(*types.Chan); ok {
				s.toInterface(info, x.Value, ch.Elem())
			}
		case *ast.CompositeLit:
			t := typeOf(x)
			if t == nil {
				break
			}
			switch u := t.Underlying().(type) {
			case *types.Struct:
				for i, el := range x.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						if id, ok := kv.Key.(*ast.Ident); ok {
							if v, ok := info.Uses[id].(*types.Var); ok {
								s.toInterface(info, kv.Value, v.Type())
							}
						}
					} else if i < u.NumFields() {
						s.toInterface(info, el, u.Field(i).Type())
					}
				}
			case *types.Slice:
				for _, el := range x.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						el = kv.Value
					}
					s.toInterface(info, el, u.Elem())
				}
			case *types.Array:
				for _, el := range x.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						el = kv.Value
					}
					s.toInterface(info, el, u.Elem())
				}
			case *types.Map:
				for _, el := range x.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						s.toInterface(info, kv.Key, u.Key())
						s.toInterface(info, kv.Value, u.Elem())
					}
				}
			}
		}
		return true
	})
}

// isWrite reports whether the identifier on top of the stack, which
// resolves to a field, is being written and not read.
func isWrite(stack []ast.Node) bool {
	n := len(stack)
	id := stack[n-1]
	if n < 2 {
		return false
	}
	// A key of a composite literal: T{f: v}.
	if kv, ok := stack[n-2].(*ast.KeyValueExpr); ok && kv.Key == id {
		if n >= 3 {
			if _, ok := stack[n-3].(*ast.CompositeLit); ok {
				return true
			}
		}
		return false
	}
	sel, ok := stack[n-2].(*ast.SelectorExpr)
	if !ok || sel.Sel != id {
		return false
	}
	// Climb from x.f through (x.f) and x.f[i] to what holds it.
	var child ast.Node = sel
	i := n - 3
climb:
	for i >= 0 {
		switch p := stack[i].(type) {
		case *ast.ParenExpr:
			child = p
			i--
			continue
		case *ast.IndexExpr:
			if p.X == child {
				child = p
				i--
				continue
			}
		}
		break climb
	}
	if i < 0 {
		return false
	}
	switch p := stack[i].(type) {
	case *ast.AssignStmt:
		for _, lhs := range p.Lhs {
			if lhs == child {
				return true
			}
		}
	case *ast.IncDecStmt:
		return p.X == child
	case *ast.CallExpr:
		// x.f = append(x.f, ...): the read is only to write it back.
		if fn, ok := p.Fun.(*ast.Ident); ok && fn.Name == "append" && len(p.Args) > 0 && p.Args[0] == child && i >= 1 {
			if as, ok := stack[i-1].(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 && as.Rhs[0] == p {
				return types.ExprString(as.Lhs[0]) == types.ExprString(sel)
			}
		}
	}
	return false
}

func main() {
	goarch := flag.String("goarch", build.Default.GOARCH, "GOARCH to analyse the library for")
	tags := flag.String("tags", "", "comma-separated build tags")
	verbose := flag.Bool("v", false, "say for each field whether it is written")
	flag.Parse()

	// As in scripts/unreferenced: the configuration decides which of the
	// library's files are read, and the standard library is type-checked as
	// the host builds it.
	ctx := build.Default
	ctx.GOOS = "linux"
	ctx.GOARCH = *goarch
	ctx.CgoEnabled = false
	if *tags != "" {
		ctx.BuildTags = strings.Split(*tags, ",")
	}

	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "unreadfields:", err)
		os.Exit(1)
	}
	fset := token.NewFileSet()
	l := &loader{
		ctx: &ctx, root: root, fset: fset,
		std:   importer.ForCompiler(fset, "source", nil),
		pkgs:  map[string]*types.Package{},
		infos: map[string]*types.Info{},
		files: map[string][]*ast.File{},
		stack: map[string]bool{},
	}
	paths, err := libraryPackages(&ctx, root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "unreadfields:", err)
		os.Exit(1)
	}
	for _, path := range paths {
		if _, err := l.Import(path); err != nil {
			fmt.Fprintf(os.Stderr, "unreadfields: %s does not type-check for linux/%s: %v\n", path, *goarch, err)
			os.Exit(1)
		}
	}

	// The fields of every struct type declared at package level.
	s := &sweep{fields: map[*types.Var]*field{}, seen: map[types.Type]int{}}
	for path, files := range l.files {
		info := l.infos[path]
		for _, f := range files {
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.TYPE {
					continue
				}
				for _, sp := range gd.Specs {
					ts := sp.(*ast.TypeSpec)
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					for _, fl := range st.Fields.List {
						names := fl.Names
						if len(names) == 0 {
							// An embedded field is declared by its type's name.
							t := fl.Type
							if star, ok := t.(*ast.StarExpr); ok {
								t = star.X
							}
							switch x := t.(type) {
							case *ast.Ident:
								names = []*ast.Ident{x}
							case *ast.SelectorExpr:
								names = []*ast.Ident{x.Sel}
							}
						}
						for _, name := range names {
							if name.Name == "_" {
								continue
							}
							var v *types.Var
							if len(fl.Names) == 0 {
								// Find the embedded field's object on the struct type.
								if named, ok := info.Defs[ts.Name].Type().(*types.Named); ok {
									if u, ok := named.Underlying().(*types.Struct); ok {
										for i := 0; i < u.NumFields(); i++ {
											if u.Field(i).Embedded() && u.Field(i).Name() == name.Name {
												v = u.Field(i)
											}
										}
									}
								}
							} else {
								v, _ = info.Defs[name].(*types.Var)
							}
							if v == nil {
								continue
							}
							s.fields[v] = &field{
								owner: ts.Name.Name, pkg: path,
								public: path == rootPath && token.IsExported(ts.Name.Name) && token.IsExported(name.Name),
							}
						}
					}
				}
			}
		}
	}

	for path, files := range l.files {
		info := l.infos[path]
		for _, f := range files {
			// Every use of a field by name, as a read or a write.
			var stack []ast.Node
			ast.Inspect(f, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				stack = append(stack, n)
				switch x := n.(type) {
				case *ast.Ident:
					v, ok := info.Uses[x].(*types.Var)
					if !ok || !v.IsField() {
						return true
					}
					fi := s.fields[v.Origin()]
					if fi == nil {
						return true
					}
					if isWrite(stack) {
						fi.writes++
					} else {
						fi.reads++
					}
				case *ast.SelectorExpr:
					// x.f where f is promoted through embedded fields reads
					// each of those on the way.
					if sel := info.Selections[x]; sel != nil && len(sel.Index()) > 1 {
						t := sel.Recv()
						for _, idx := range sel.Index()[:len(sel.Index())-1] {
							if p, ok := t.Underlying().(*types.Pointer); ok {
								t = p.Elem()
							}
							st, ok := t.Underlying().(*types.Struct)
							if !ok {
								break
							}
							if fi := s.fields[st.Field(idx).Origin()]; fi != nil {
								fi.reads++
							}
							t = st.Field(idx).Type()
						}
					}
				case *ast.CompositeLit:
					// A literal that gives its values by position writes
					// every field.
					tv, ok := info.Types[x]
					if !ok || len(x.Elts) == 0 {
						return true
					}
					if st, ok := tv.Type.Underlying().(*types.Struct); ok {
						if _, keyed := x.Elts[0].(*ast.KeyValueExpr); !keyed {
							for i := 0; i < st.NumFields() && i < len(x.Elts); i++ {
								if fi := s.fields[st.Field(i).Origin()]; fi != nil {
									fi.writes++
								}
							}
						}
					}
				}
				return true
			})
			s.wholeUses(info, f)
		}
	}

	var out []string
	for v, fi := range s.fields {
		if fi.reads > 0 || fi.public {
			continue
		}
		p := fset.Position(v.Pos())
		rel, err := filepath.Rel(root, p.Filename)
		if err != nil {
			rel = p.Filename
		}
		line := fmt.Sprintf("%s: %s.%s", filepath.ToSlash(rel), fi.owner, v.Name())
		if *verbose {
			if fi.writes > 0 {
				line += fmt.Sprintf("\twritten %d time(s), never read", fi.writes)
			} else {
				line += "\tnever written, never read"
			}
		}
		out = append(out, line)
	}
	sort.Strings(out)
	for _, line := range out {
		fmt.Println(line)
	}
	if *verbose {
		sort.Strings(s.whole)
		var names []string
		for i, w := range s.whole {
			if i == 0 || w != s.whole[i-1] {
				names = append(names, w)
			}
		}
		fmt.Fprintf(os.Stderr, "unreadfields: %d struct type(s) are used whole somewhere, so none of their fields can be reported: %s\n",
			len(names), strings.Join(names, ", "))
	}
}
