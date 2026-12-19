// Command deadroots writes a main package that statically calls every exported
// function and method of the go-jpeg2000 root package, so that
// golang.org/x/tools/cmd/deadcode can take the library's public API as its set
// of roots. A library has no main of its own, and without one deadcode has
// nowhere to start. scripts/deadcode.sh runs it; run it with the repository
// root as the working directory and it prints the program on standard output.
//
// A function or method whose signature it cannot spell from outside the
// package is reported on standard error and left out. That makes the roots
// incomplete, so scripts/deadcode.sh treats any such report as a failure.
package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const rootPath = "github.com/mrjoshuak/go-jpeg2000"

func main() {
	dir, _ := os.Getwd()
	bp, err := build.Default.ImportDir(dir, 0)
	if err != nil {
		panic(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			panic(err)
		}
		files = append(files, f)
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := conf.Check(rootPath, fset, files, nil)
	if err != nil {
		panic(err)
	}

	imports := map[string]string{rootPath: "j"}
	qual := func(p *types.Package) string {
		if p.Path() == rootPath {
			return "j"
		}
		imports[p.Path()] = p.Name()
		return p.Name()
	}
	nameable := func(t types.Type) bool {
		ok := true
		var walk func(types.Type)
		seen := map[types.Type]bool{}
		walk = func(t types.Type) {
			if seen[t] {
				return
			}
			seen[t] = true
			switch u := t.(type) {
			case *types.Named:
				if o := u.Obj(); o.Pkg() != nil && !o.Exported() {
					ok = false
				}
			case *types.Pointer:
				walk(u.Elem())
			case *types.Slice:
				walk(u.Elem())
			case *types.Array:
				walk(u.Elem())
			case *types.Map:
				walk(u.Key())
				walk(u.Elem())
			case *types.Chan:
				walk(u.Elem())
			case *types.Signature:
				for i := 0; i < u.Params().Len(); i++ {
					walk(u.Params().At(i).Type())
				}
				for i := 0; i < u.Results().Len(); i++ {
					walk(u.Results().At(i).Type())
				}
			}
		}
		walk(t)
		return ok
	}
	args := func(sig *types.Signature) (string, bool) {
		var parts []string
		n := sig.Params().Len()
		for i := 0; i < n; i++ {
			if sig.Variadic() && i == n-1 {
				break
			}
			pt := sig.Params().At(i).Type()
			if !nameable(pt) {
				return "", false
			}
			if p, ok := pt.(*types.Pointer); ok {
				if n, ok := p.Elem().(*types.Named); ok && n.Obj().Pkg() != nil &&
					strings.Contains(n.Obj().Pkg().Path(), "/internal/") {
					parts = append(parts, "nil")
					continue
				}
			}
			parts = append(parts, "*new("+types.TypeString(pt, qual)+")")
		}
		return strings.Join(parts, ", "), true
	}

	var calls []string
	scope := pkg.Scope()
	names := scope.Names()
	sort.Strings(names)
	for _, name := range names {
		obj := scope.Lookup(name)
		if !obj.Exported() {
			continue
		}
		switch o := obj.(type) {
		case *types.Func:
			a, ok := args(o.Type().(*types.Signature))
			if !ok {
				fmt.Fprintln(os.Stderr, "skip func", name)
				continue
			}
			calls = append(calls, fmt.Sprintf("j.%s(%s)", name, a))
		case *types.TypeName:
			if types.IsInterface(o.Type()) {
				continue
			}
			ms := types.NewMethodSet(types.NewPointer(o.Type()))
			for i := 0; i < ms.Len(); i++ {
				m := ms.At(i).Obj().(*types.Func)
				if !m.Exported() {
					continue
				}
				a, ok := args(m.Type().(*types.Signature))
				if !ok {
					fmt.Fprintln(os.Stderr, "skip method", name, m.Name())
					continue
				}
				calls = append(calls, fmt.Sprintf("(*new(*j.%s)).%s(%s)", name, m.Name(), a))
			}
		}
	}

	var b strings.Builder
	b.WriteString("package main\n\nimport (\n\t\"os\"\n")
	var paths []string
	for p := range imports {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		fmt.Fprintf(&b, "\t%s %q\n", imports[p], p)
	}
	b.WriteString(")\n\nfunc main() {\n\tif len(os.Args) < 1000 {\n\t\treturn\n\t}\n")
	for _, c := range calls {
		b.WriteString("\t" + c + "\n")
	}
	b.WriteString("}\n")
	fmt.Print(b.String())
}
