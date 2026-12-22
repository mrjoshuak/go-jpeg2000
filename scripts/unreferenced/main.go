// Command unreferenced lists the functions and methods of the library that
// no file of the library refers to. scripts/deadcode.sh runs it beside
// golang.org/x/tools/cmd/deadcode, for the same build configurations, and
// holds what the two find to one list.
//
// It exists because of what deadcode cannot see. deadcode follows calls from
// the public API, and to stay sound it has to assume reflection: once a
// type's value is converted to an interface, which putting it in a sync.Pool
// does, every exported method of that type, and of every type its fields
// reach, counts as called. The Part 1 block coder is such a type. A second
// block encoder sat on it as an exported method that nothing called, with
// eleven functions only it used, and the gate passed.
//
// This program does not follow calls and assumes nothing. It type-checks
// every package of the library without its tests and reports each function
// and method declared in one that no identifier anywhere in those packages
// resolves to, other than inside its own body. The roots are the same as
// deadcode's: an exported function of the root package, or an exported
// method of one of its exported types, is the public API and is never
// reported. Neither are init functions. The commands under scripts/ are not
// the library: they are not searched and their use of a function does not
// count, as it does not for deadcode.
//
// A method that is only ever called through an interface, such as an Error
// or a Read, has no reference this can see, and is reported. That is the
// cost of assuming nothing, and it is paid in the open: such a method goes
// on scripts/deadcode-known.txt as held, with the interface that calls it as
// the reason.
//
// The check is one level deep: a function used only by a function that is
// itself unreferenced counts as used until that one is deleted, and is
// reported on the next run.
//
//	go run ./scripts/unreferenced [-goarch arch] [-tags a,b]
//
// Run it with the repository root as the working directory. It prints one
// line for each finding, "<file>: <Func>" or "<file>: <Type>.<Method>", the
// form scripts/deadcode.sh reduces deadcode's output to.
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
		Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{},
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

// receiver returns the name of the type a method is declared on, without
// its pointer or type parameters, and "" for a function.
func receiver(fn *types.Func) string {
	recv := fn.Type().(*types.Signature).Recv()
	if recv == nil {
		return ""
	}
	t := recv.Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := t.(*types.Named); ok {
		return n.Obj().Name()
	}
	return "?"
}

func main() {
	goarch := flag.String("goarch", build.Default.GOARCH, "GOARCH to analyse the library for")
	tags := flag.String("tags", "", "comma-separated build tags")
	flag.Parse()

	// The configuration decides which of the library's files are read. The
	// standard library is type-checked as the host builds it: the library
	// uses none of it that differs from one architecture to the next, and
	// its source does not type-check for every target from every host.
	ctx := build.Default
	ctx.GOOS = "linux"
	ctx.GOARCH = *goarch
	ctx.CgoEnabled = false
	if *tags != "" {
		ctx.BuildTags = strings.Split(*tags, ",")
	}

	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "unreferenced:", err)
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
		fmt.Fprintln(os.Stderr, "unreferenced:", err)
		os.Exit(1)
	}
	for _, path := range paths {
		if _, err := l.Import(path); err != nil {
			fmt.Fprintf(os.Stderr, "unreferenced: %s does not type-check for linux/%s: %v\n", path, *goarch, err)
			os.Exit(1)
		}
	}

	// Every function and method the library declares, and where its
	// declaration begins and ends, so that a function calling itself is not
	// taken for a caller.
	type span struct{ from, to token.Pos }
	body := map[*types.Func]span{}
	var declared []*types.Func
	for path, files := range l.files {
		info := l.infos[path]
		for _, f := range files {
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				fn, ok := info.Defs[fd.Name].(*types.Func)
				if !ok {
					continue
				}
				body[fn] = span{fd.Pos(), fd.End()}
				declared = append(declared, fn)
			}
		}
	}

	referenced := map[*types.Func]bool{}
	for _, info := range l.infos {
		for id, obj := range info.Uses {
			fn, ok := obj.(*types.Func)
			if !ok {
				continue
			}
			fn = fn.Origin()
			if s, ok := body[fn]; ok && id.Pos() >= s.from && id.Pos() < s.to {
				continue
			}
			referenced[fn] = true
		}
	}

	var out []string
	for _, fn := range declared {
		if referenced[fn] || fn.Name() == "init" || fn.Name() == "_" {
			continue
		}
		recv := receiver(fn)
		if fn.Pkg().Path() == rootPath && fn.Exported() && (recv == "" || token.IsExported(recv)) {
			continue
		}
		file, err := filepath.Rel(root, fset.Position(fn.Pos()).Filename)
		if err != nil {
			file = fset.Position(fn.Pos()).Filename
		}
		name := fn.Name()
		if recv != "" {
			name = recv + "." + name
		}
		out = append(out, filepath.ToSlash(file)+": "+name)
	}
	sort.Strings(out)
	for _, line := range out {
		fmt.Println(line)
	}
}
