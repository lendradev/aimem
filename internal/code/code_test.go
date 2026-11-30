package code

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFile writes one file into a directory tree.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sampleRepo builds a small two package repository and returns its root.
//
// The repository is written to a temp dir so the parser sees real files on
// disk, which is what the type checker needs.
func sampleRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/sample\n\ngo 1.26\n")
	writeFile(t, filepath.Join(root, "lib", "lib.go"), `package lib

// Greet returns a greeting for name.
func Greet(name string) string {
	return "hello " + name
}

// Counter counts things.
type Counter struct {
	n int
}

// Add increases the counter.
func (c *Counter) Add() int {
	c.n++
	return c.n
}
`)
	writeFile(t, filepath.Join(root, "main.go"), `package main

import (
	"fmt"

	"example.com/sample/lib"
)

func main() {
	fmt.Println(lib.Greet("world"))
	c := &lib.Counter{}
	c.Add()
}
`)
	return root
}

// openTestStore opens a code store whose root is the given project
// directory.
//
// The root matters: the store reads source from disk, so it has to point at
// the same tree the index was built from.
func openTestStore(t *testing.T, root string) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "code.db"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// The parser must find the symbols of every package, with the qualified name
// an agent would type.
func TestParserFindsSymbols(t *testing.T) {
	root := sampleRepo(t)
	p, err := NewParser(root)
	if err != nil {
		t.Fatal(err)
	}
	packages, err := p.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) != 2 {
		t.Fatalf("got %d packages, want 2: %+v", len(packages), packages)
	}
	names := map[string]bool{}
	for _, pkg := range packages {
		for _, sym := range pkg.Symbols {
			names[sym.Qualified] = true
		}
	}
	for _, want := range []string{"lib.Greet", "lib.Counter", "lib.Counter.Add", "main.main"} {
		if !names[want] {
			t.Errorf("symbol %q not indexed, got %v", want, names)
		}
	}
}

// A method must keep its receiver in the qualified name, so two methods with
// the same name on different types stay apart.
func TestParserQualifiesMethods(t *testing.T) {
	root := sampleRepo(t)
	p, err := NewParser(root)
	if err != nil {
		t.Fatal(err)
	}
	packages, err := p.Parse()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, pkg := range packages {
		for _, sym := range pkg.Symbols {
			if sym.Name == "Add" {
				found = true
				if sym.Qualified != "lib.Counter.Add" {
					t.Errorf("got qualified name %q, want lib.Counter.Add", sym.Qualified)
				}
				if sym.Kind != KindFunc {
					t.Errorf("got kind %q, want %q", sym.Kind, KindFunc)
				}
			}
		}
	}
	if !found {
		t.Error("method Add not indexed")
	}
}

// The call graph is the point of the index, so the edge from main to the
// library function and to the method must both exist.
//
// The method call is the case that needs the type checker: from the syntax
// tree alone, "c.Add()" says nothing about which Add is meant.
func TestParserResolvesCallEdges(t *testing.T) {
	root := sampleRepo(t)
	p, err := NewParser(root)
	if err != nil {
		t.Fatal(err)
	}
	packages, err := p.Parse()
	if err != nil {
		t.Fatal(err)
	}
	edges := map[string]bool{}
	for _, pkg := range packages {
		for _, e := range pkg.Edges {
			edges[e.Src+" -> "+e.Dst] = true
		}
	}
	want := []string{
		"example.com/sample.main -> example.com/sample/lib.Greet",
		"example.com/sample.main -> example.com/sample/lib.Counter.Add",
	}
	for _, w := range want {
		if !edges[w] {
			t.Errorf("edge %q not resolved, got %v", w, edges)
		}
	}
}

// An index must survive a round trip through the database.
func TestIndexRoundTrip(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	res, err := Index(st, IndexOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.Symbols == 0 {
		t.Fatal("index holds no symbol")
	}
	if res.Edges == 0 {
		t.Fatal("index holds no edge")
	}
	if res.Files != 2 {
		t.Errorf("got %d files, want 2", res.Files)
	}

	sym, err := st.Resolve("Greet")
	if err != nil {
		t.Fatal(err)
	}
	if sym.Qualified != "lib.Greet" {
		t.Errorf("got %q, want lib.Greet", sym.Qualified)
	}
	if !strings.Contains(sym.Doc, "Greet returns a greeting") {
		t.Errorf("doc comment missing: %q", sym.Doc)
	}

	callers, err := st.Callers(sym.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(callers) != 1 {
		t.Fatalf("got %d callers, want 1: %+v", len(callers), callers)
	}
	if callers[0].Symbol.Qualified != "main.main" {
		t.Errorf("got caller %q, want main.main", callers[0].Symbol.Qualified)
	}
}

// The full text search must find a symbol by its name and by its doc
// comment.
func TestSearchFindsByNameAndDoc(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	if _, err := Index(st, IndexOptions{Root: root}); err != nil {
		t.Fatal(err)
	}

	hits, err := st.Search(`"greet"`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("no hit for greet")
	}
	if hits[0].Name != "Greet" {
		t.Errorf("got %q first, want Greet", hits[0].Name)
	}

	hits, err = st.Search(`"counter"`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("no hit for counter")
	}
}

// The impact walk must report the callers of a symbol and the callers of
// those callers.
func TestImpactWalksCallers(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	if _, err := Index(st, IndexOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	sym, err := st.Resolve("Greet")
	if err != nil {
		t.Fatal(err)
	}
	impact, err := st.Impact(sym.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(impact) != 1 {
		t.Fatalf("got %d affected symbols, want 1: %v", len(impact), impact)
	}
	for id := range impact {
		got, err := st.SymbolByID(id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Qualified != "main.main" {
			t.Errorf("got %q, want main.main", got.Qualified)
		}
	}
}

// Indexing twice must not report every file as changed, because the content
// hash of an untouched file stays the same.
func TestIndexIsIdempotent(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	first, err := Index(st, IndexOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if first.Unchanged != 0 {
		t.Errorf("first run reports %d unchanged, want 0", first.Unchanged)
	}
	second, err := Index(st, IndexOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if second.Unchanged != first.Files {
		t.Errorf("second run reports %d unchanged, want %d", second.Unchanged, first.Files)
	}
	if len(second.Changed) != 0 {
		t.Errorf("second run reports changed files: %v", second.Changed)
	}
	if second.Symbols != first.Symbols {
		t.Errorf("symbol count changed: %d then %d", first.Symbols, second.Symbols)
	}
}

// A changed file must be reported as changed.
func TestIndexReportsChangedFile(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	if _, err := Index(st, IndexOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "lib", "lib.go"), `package lib

// Greet returns a greeting for name.
func Greet(name string) string {
	return "hi " + name
}
`)
	res, err := Index(st, IndexOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Changed) != 1 || res.Changed[0] != "lib/lib.go" {
		t.Errorf("got changed %v, want [lib/lib.go]", res.Changed)
	}
}

// The explore call must answer a question about the code.
func TestExploreAnswersQuestion(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	if _, err := Index(st, IndexOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	res, err := Explore(st, "Greet", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Symbols) == 0 {
		t.Fatal("explore found no symbol")
	}
	if res.Symbols[0].Qualified != "lib.Greet" {
		t.Errorf("got %q first, want lib.Greet", res.Symbols[0].Qualified)
	}
	if len(res.Callers) != 1 {
		t.Errorf("got %d callers, want 1", len(res.Callers))
	}
	if res.IndexAge == "" {
		t.Error("index age is empty")
	}
}

// A query that matches nothing must report no match, not an error.
func TestExploreWithoutMatch(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	if _, err := Index(st, IndexOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	res, err := Explore(st, "zzzznotasymbol", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Symbols) != 0 {
		t.Errorf("got %d symbols, want 0", len(res.Symbols))
	}
}

// The source of a symbol must be read from disk, so the index never holds a
// second copy of the code.
func TestSourceReadsFromDisk(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	if _, err := Index(st, IndexOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	sym, err := st.Resolve("Greet")
	if err != nil {
		t.Fatal(err)
	}
	source, err := st.Source(sym)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(source, "func Greet(name string) string") {
		t.Errorf("source missing the function: %q", source)
	}
	if !strings.Contains(source, "hello ") {
		t.Errorf("source missing the body: %q", source)
	}
}

// A repository without a go.mod must still be indexed, because the symbols
// do not depend on the module path.
func TestIndexWithoutGoMod(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "solo.go"), `package solo

// Solo does something.
func Solo() {}
`)
	st := openTestStore(t, root)
	res, err := Index(st, IndexOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.Symbols == 0 {
		t.Fatal("index holds no symbol")
	}
	sym, err := st.Resolve("Solo")
	if err != nil {
		t.Fatal(err)
	}
	if sym.Qualified != "solo.Solo" {
		t.Errorf("got %q, want solo.Solo", sym.Qualified)
	}
}

// A store that was never indexed must report that it holds nothing.
func TestEmptyStoreHasNoIndex(t *testing.T) {
	st := openTestStore(t, t.TempDir())
	if st.Exists() {
		t.Error("a fresh store reports an existing index")
	}
}

// A path that points outside the indexed project must be refused. The path
// comes from the database, so an index that names another file must not be
// able to make the tool read it.
func TestSourceRefusesPathOutsideRoot(t *testing.T) {
	root := sampleRepo(t)
	st := openTestStore(t, root)
	if _, err := Index(st, IndexOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(root), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"../secret.txt", "/etc/passwd", "lib/../../secret.txt"} {
		if _, err := st.FileSource(rel); err == nil {
			t.Errorf("path %q was read, want refusal", rel)
		}
	}
	sym := Symbol{FilePath: "../secret.txt", Line: 1, EndLine: 2}
	if _, err := st.Source(sym); err == nil {
		t.Error("a symbol outside the project was read, want refusal")
	}
}
