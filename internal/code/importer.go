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

// moduleInfo describes the Go module a repository root belongs to.
type moduleInfo struct {
	// Root is the directory that holds go.mod.
	Root string
	// Path is the module path from go.mod, for example
	// "github.com/lendradev/aimem".
	Path string
}

// findModule walks up from root looking for go.mod. A directory without one
// still yields a usable result: the module path is then empty and import
// paths cannot be resolved, but the symbol index is still built from the
// source.
func findModule(root string) (moduleInfo, error) {
	dir := root
	for {
		if data, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
			return moduleInfo{Root: dir, Path: modulePath(data)}, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return moduleInfo{Root: root}, nil
		}
		dir = parent
	}
}

// modulePath reads the module path out of a go.mod file.
func modulePath(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return ""
}

// repoImporter resolves import paths against the packages of one repository.
//
// It is deliberately forgiving: a package outside the repository cannot be
// resolved from source, so the import fails and the type checker records the
// error and carries on. The call graph of the repository itself stays
// complete, which is what an impact analysis needs.
type repoImporter struct {
	byPath map[string]string // import path -> directory
	fset   *token.FileSet
	pkgs   map[string]*types.Package
}

func (im *repoImporter) Import(path string) (*types.Package, error) {
	if pkg, ok := im.pkgs[path]; ok {
		return pkg, nil
	}
	dir, ok := im.byPath[path]
	if !ok {
		return nil, fmt.Errorf("package %q is not part of the repository", path)
	}
	// Register before checking so a cyclic import resolves to the placeholder
	// instead of recursing forever.
	im.pkgs[path] = types.NewPackage(path, path)

	files, err := goFilesIn(dir)
	if err != nil {
		return nil, err
	}
	parsed := make([]*ast.File, 0, len(files))
	for _, file := range files {
		f, err := parser.ParseFile(im.fset, file, nil, parser.ParseComments)
		if err != nil {
			continue
		}
		parsed = append(parsed, f)
	}
	if len(parsed) == 0 {
		return nil, fmt.Errorf("no readable Go files in %q", dir)
	}
	conf := types.Config{Importer: im, Error: func(error) {}}
	pkg, err := conf.Check(path, im.fset, parsed, nil)
	if err != nil && pkg == nil {
		return nil, err
	}
	im.pkgs[path] = pkg
	return pkg, nil
}

// goFilesIn lists the non test Go files of one directory.
func goFilesIn(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, filepath.Join(dir, name))
	}
	sort.Strings(files)
	return files, nil
}

// namedTypeName returns the bare name of a named type, without its type
// arguments. A generic receiver "Store[T]" is stored as "Store", so the
// symbol id stays stable no matter which instantiation the caller used.
func namedTypeName(t types.Type) string {
	switch typ := t.(type) {
	case *types.Named:
		return typ.Obj().Name()
	case *types.Pointer:
		return namedTypeName(typ.Elem())
	case *types.Alias:
		return namedTypeName(types.Unalias(typ))
	}
	return ""
}

// exprTypeName returns the name of a type expression, or an empty string when
// the expression is not a plain named type.
func exprTypeName(info *types.Info, expr ast.Expr) string {
	tv, ok := info.Types[expr]
	if !ok {
		return ""
	}
	return namedTypeName(tv.Type)
}

// typeName renders a type expression as a short, readable string for the
// signature field.
func typeName(info *types.Info, expr ast.Expr) string {
	tv, ok := info.Types[expr]
	if !ok {
		return ""
	}
	return types.TypeString(tv.Type, func(p *types.Package) string { return p.Name() })
}

// signatureOf renders the parameter list and result of a function.
func signatureOf(info *types.Info, decl *ast.FuncDecl) string {
	if decl.Type == nil {
		return ""
	}
	params := decl.Type.Params
	var b strings.Builder
	if params != nil && len(params.List) > 0 {
		b.WriteString("(")
		for i, field := range params.List {
			if i > 0 {
				b.WriteString(", ")
			}
			name := ""
			if len(field.Names) > 0 {
				name = field.Names[0].Name + " "
			}
			b.WriteString(name + typeName(info, field.Type))
		}
		b.WriteString(")")
	}
	if decl.Type.Results != nil && len(decl.Type.Results.List) > 0 {
		b.WriteString(" ")
		for i, field := range decl.Type.Results.List {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(typeName(info, field.Type))
		}
	}
	return b.String()
}

// trimDoc shortens a doc comment and normalizes it to a single paragraph.
func trimDoc(doc string) string {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return ""
	}
	if len(doc) > MaxDocBytes {
		doc = doc[:MaxDocBytes]
	}
	return doc
}
