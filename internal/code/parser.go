package code

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Parser extracts the symbols and call edges of a Go repository.
//
// The call graph comes from the type checker, not from the syntax tree. A
// syntax-only pass can see that "x.Do()" is a call, but not that x is a
// *Store, so it cannot tell which Do is meant. The type checker knows, so the
// edges it produces point at real definitions.
type Parser struct {
	root string
	mod  moduleInfo
	fset *token.FileSet
	im   *repoImporter
	// packages holds every import path that belongs to this repository.
	packages map[string]string
}

// NewParser prepares a parser for the repository at root.
func NewParser(root string) (*Parser, error) {
	mod, err := findModule(root)
	if err != nil {
		return nil, err
	}
	p := &Parser{
		root:     root,
		mod:      mod,
		fset:     token.NewFileSet(),
		packages: map[string]string{},
	}
	p.im = &repoImporter{
		byPath: p.packages,
		fset:   p.fset,
		pkgs:   map[string]*types.Package{},
	}
	return p, nil
}

// Module returns the module the repository belongs to.
func (p *Parser) Module() moduleInfo { return p.mod }

// Package is one parsed Go package.
type Package struct {
	ImportPath string
	Dir        string
	Files      []string
	Symbols    []Symbol
	Edges      []Edge
}

// Parse walks the repository and returns every package it found.
//
// A package whose type check fails is still returned: the symbols come from
// the syntax tree, and the edges are whatever the type checker managed to
// resolve. A repository with an unbuildable dependency should still be
// partly searchable.
func (p *Parser) Parse() ([]Package, error) {
	dirs, err := p.packageDirs()
	if err != nil {
		return nil, err
	}
	var out []Package
	for _, dir := range dirs {
		pkg, err := p.parsePackage(dir)
		if err != nil {
			continue
		}
		if len(pkg.Symbols) == 0 {
			continue
		}
		out = append(out, pkg)
	}
	return out, nil
}

// packageDirs lists the directories that hold Go files, together with the
// import path of each package.
func (p *Parser) packageDirs() ([]string, error) {
	seen := map[string]bool{}
	var dirs []string
	err := filepath.Walk(p.root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skipDir(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir := filepath.Dir(path)
		if seen[dir] {
			return nil
		}
		seen[dir] = true
		dirs = append(dirs, dir)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(dirs)

	// The import path of a package is its path relative to the module root.
	for _, dir := range dirs {
		rel, err := filepath.Rel(p.mod.Root, dir)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			p.packages[p.mod.Path] = dir
			continue
		}
		p.packages[p.mod.Path+"/"+rel] = dir
	}
	return dirs, nil
}

// skipDir reports whether a directory holds no source worth indexing.
func skipDir(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "dist", "build", "target",
		".aimem", ".claude", "testdata", "spike":
		return true
	}
	return false
}

// parsePackage extracts the symbols and edges of one package.
func (p *Parser) parsePackage(dir string) (Package, error) {
	files, err := goFilesIn(dir)
	if err != nil {
		return Package{}, err
	}
	importPath := p.importPathOf(dir)

	parsed := make([]*ast.File, 0, len(files))
	rel := make([]string, 0, len(files))
	for _, file := range files {
		f, err := parser.ParseFile(p.fset, file, nil, parser.ParseComments)
		if err != nil {
			continue
		}
		parsed = append(parsed, f)
		if r, err := filepath.Rel(p.root, file); err == nil {
			rel = append(rel, filepath.ToSlash(r))
		} else {
			rel = append(rel, filepath.Base(file))
		}
	}
	if len(parsed) == 0 {
		return Package{}, fmt.Errorf("no readable Go files in %s", dir)
	}

	conf := types.Config{
		Importer: p.im,
		// Type errors are expected in a repository that does not build. The
		// checker still records what it did resolve, so the errors are
		// dropped instead of aborting the package.
		Error: func(error) {},
	}
	info := &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		// Types records the type of every expression. Without it the
		// receiver type of a method is unknown, and the method loses its
		// qualifier.
		Types: map[ast.Expr]types.TypeAndValue{},
	}
	// The package name passed to Check must be the full import path. With
	// the bare package name the internal/ visibility rule rejects every
	// import of the package.
	_, _ = conf.Check(importPath, p.fset, parsed, info)

	pkg := Package{ImportPath: importPath, Dir: dir, Files: rel}
	pkg.Symbols = p.symbols(parsed, rel, importPath, info)
	pkg.Edges = p.edges(parsed, rel, importPath, info)
	return pkg, nil
}

// importPathOf returns the import path of the package in dir.
func (p *Parser) importPathOf(dir string) string {
	for path, d := range p.packages {
		if d == dir {
			return path
		}
	}
	// A package outside the module root: use its directory name so the
	// symbols stay distinguishable.
	return filepath.Base(dir)
}

// symbols collects the declarations of a package.
func (p *Parser) symbols(files []*ast.File, rel []string, importPath string, info *types.Info) []Symbol {
	var out []Symbol
	for i, file := range files {
		path := ""
		if i < len(rel) {
			path = rel[i]
		}
		pkgName := file.Name.Name
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				name := d.Name.Name
				recv := ""
				if d.Recv != nil && len(d.Recv.List) > 0 {
					recv = exprTypeName(info, d.Recv.List[0].Type)
				}
				qualified := pkgName + "." + name
				if recv != "" {
					qualified = pkgName + "." + recv + "." + name
				}
				out = append(out, Symbol{
					ID:        objectID(importPath, recv, name),
					Pkg:       pkgName,
					Kind:      KindFunc,
					Name:      name,
					Qualified: qualified,
					FilePath:  path,
					Line:      p.fset.Position(d.Pos()).Line,
					EndLine:   p.fset.Position(d.End()).Line,
					Signature: signatureOf(info, d),
					Doc:       trimDoc(docText(d.Doc)),
					Exported:  ast.IsExported(name),
				})
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						name := s.Name.Name
						out = append(out, Symbol{
							ID:        objectID(importPath, "", name),
							Pkg:       pkgName,
							Kind:      KindType,
							Name:      name,
							Qualified: pkgName + "." + name,
							FilePath:  path,
							Line:      p.fset.Position(s.Pos()).Line,
							EndLine:   p.fset.Position(s.End()).Line,
							Signature: typeName(info, s.Type),
							Doc:       trimDoc(docText(s.Doc)),
							Exported:  ast.IsExported(name),
						})
					case *ast.ValueSpec:
						for _, n := range s.Names {
							out = append(out, Symbol{
								ID:        objectID(importPath, "", n.Name),
								Pkg:       pkgName,
								Kind:      KindValue,
								Name:      n.Name,
								Qualified: pkgName + "." + n.Name,
								FilePath:  path,
								Line:      p.fset.Position(n.Pos()).Line,
								EndLine:   p.fset.Position(n.End()).Line,
								Doc:       trimDoc(docText(s.Doc)),
								Exported:  ast.IsExported(n.Name),
							})
						}
					}
				}
			}
		}
	}
	return out
}

// edges collects the calls between the symbols of a package.
//
// Only calls that reach a symbol inside the same repository are kept. A call
// into the standard library has no definition to point at, so an edge to it
// would be a dead end.
func (p *Parser) edges(files []*ast.File, rel []string, importPath string, info *types.Info) []Edge {
	var out []Edge
	for i, file := range files {
		path := ""
		if i < len(rel) {
			path = rel[i]
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			recv := ""
			if fn.Recv != nil && len(fn.Recv.List) > 0 {
				recv = exprTypeName(info, fn.Recv.List[0].Type)
			}
			src := objectID(importPath, recv, fn.Name.Name)
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				dst, ok := p.callTarget(call, info)
				if !ok || dst == src {
					return true
				}
				out = append(out, Edge{
					Src:      src,
					Dst:      dst,
					Kind:     EdgeCall,
					FilePath: path,
					Line:     p.fset.Position(call.Pos()).Line,
				})
				return true
			})
		}
	}
	return out
}

// callTarget resolves one call site to the symbol it reaches.
//
// It reports false when the target is outside the repository or is not a
// function, such as a conversion or a builtin.
func (p *Parser) callTarget(call *ast.CallExpr, info *types.Info) (string, bool) {
	var obj types.Object
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		if sel, ok := info.Selections[fun]; ok {
			// A method or field selection on a value. A field is not a call
			// target.
			if sel.Kind() != types.MethodVal {
				return "", false
			}
			obj = sel.Obj()
		} else {
			// A package qualified call: the identifier use names the
			// function in the imported package.
			obj = info.Uses[fun.Sel]
		}
	case *ast.Ident:
		obj = info.Uses[fun]
	default:
		return "", false
	}
	fn, ok := obj.(*types.Func)
	if !ok {
		return "", false
	}
	pkg := fn.Pkg()
	if pkg == nil {
		return "", false
	}
	if _, ok := p.packages[pkg.Path()]; !ok {
		return "", false
	}
	recv := ""
	if sig, ok := fn.Type().(*types.Signature); ok && sig.Recv() != nil {
		recv = namedTypeName(sig.Recv().Type())
	}
	return objectID(pkg.Path(), recv, fn.Name()), true
}

// objectID builds the unique id of a symbol.
//
// The id has to be unique across the whole repository, so it uses the import
// path rather than the package name: two packages may share a name.
func objectID(importPath, recv, name string) string {
	if recv != "" {
		return importPath + "." + recv + "." + name
	}
	return importPath + "." + name
}

// docText returns the text of a doc comment.
func docText(doc *ast.CommentGroup) string {
	if doc == nil {
		return ""
	}
	return doc.Text()
}
