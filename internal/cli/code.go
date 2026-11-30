package cli

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lendradev/aimem/internal/code"
	"github.com/lendradev/aimem/internal/engine"
)

// codeUsage prints the help of the code namespace.
func codeUsage() {
	name := currentAlias()
	fmt.Fprintf(os.Stderr, `%s code - index and query the Go source of a project

Usage:
  %s code index [path] [flags]     build or refresh the index
  %s code status [flags]           show what the index holds
  %s code recall <query> [flags]   find symbols by name, signature, or doc
  %s code show <symbol> [flags]    show one symbol with its source
  %s code callers <symbol> [flags] list what calls a symbol
  %s code callees <symbol> [flags] list what a symbol calls
  %s code impact <symbol> [flags]  show what a change would affect
  %s code files [flags]            list the indexed files

The index lives in <project-root>/.aimem/code.db and holds Go symbols and
the calls between them. It is separate from the memory database because a
code index dies with every commit while memory keeps facts for months.

Flags:
  --db PATH      override the code index database path
  --json         machine readable output
  --max-files N  cap how many files are indexed
  --no-doc       leave doc comments out of the index
  --depth N      how many steps the impact walk follows, default 2
`, name, name, name, name, name, name, name, name, name)
}

// runCode executes the code namespace.
//
// The code commands run before the memory engine is opened, so asking about
// code never creates a memory database as a side effect.
func runCode(args []string) int {
	if len(args) == 0 {
		codeUsage()
		return 2
	}
	sub := args[0]
	rest := reorderArgs(args[1:])

	switch sub {
	case "index":
		return cmdCodeIndex(rest)
	case "status":
		return cmdCodeStatus(rest)
	case "recall":
		return cmdCodeRecall(rest)
	case "show":
		return cmdCodeShow(rest)
	case "callers":
		return cmdCodeCallers(rest)
	case "callees":
		return cmdCodeCallees(rest)
	case "impact":
		return cmdCodeImpact(rest)
	case "files":
		return cmdCodeFiles(rest)
	case "help", "-h", "--help":
		codeUsage()
		return 0
	}
	fmt.Fprintf(os.Stderr, "unknown code command %q\n\n", sub)
	codeUsage()
	return 2
}

// codeFlags holds the flags shared by the code commands.
type codeFlags struct {
	dbPath   string
	jsonOut  bool
	maxFiles int
	noDoc    bool
	depth    int
}

// newCodeFlagSet builds a flag set with the shared code flags.
func newCodeFlagSet(name string) (*flag.FlagSet, *codeFlags) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	f := &codeFlags{}
	fs.StringVar(&f.dbPath, "db", "", "override the code index database path")
	fs.BoolVar(&f.jsonOut, "json", false, "machine readable output")
	fs.IntVar(&f.maxFiles, "max-files", 0, "cap how many files are indexed")
	fs.BoolVar(&f.noDoc, "no-doc", false, "leave doc comments out of the index")
	fs.IntVar(&f.depth, "depth", 2, "how many steps the impact walk follows")
	return fs, f
}

// codeRoot returns the project root and the path of the code database.
//
// The database sits next to the memory database in the project data
// directory, so both are found the same way. An explicit database path
// skips the project lookup: the index records its own root.
func codeRoot(dbOverride string) (root string, dbPath string, err error) {
	if dbOverride != "" {
		return "", dbOverride, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	root, err = engine.ResolveScope(wd)
	if err != nil {
		return "", "", err
	}
	return root, filepath.Join(root, engine.DataDirName, "code.db"), nil
}

// openCodeStore opens the code index of the current project.
//
// With an explicit database path the project scope is not resolved: the
// index itself knows which project it belongs to, so opening it by path is
// enough. Without one, the current project decides the path.
func openCodeStore(dbOverride string) (*code.Store, error) {
	if dbOverride != "" {
		return code.Open(dbOverride, "")
	}
	root, dbPath, err := codeRoot("")
	if err != nil {
		return nil, err
	}
	return code.Open(dbPath, root)
}

// cmdCodeIndex builds or refreshes the index.
func cmdCodeIndex(args []string) int {
	fs, flags := newCodeFlagSet("code index")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root := ""
	if fs.NArg() > 0 {
		root = fs.Arg(0)
	}
	if root == "" {
		resolved, err := engine.ResolveScope(mustGetwd())
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		root = resolved
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	// The database follows the indexed root, unless the path was given.
	dbPath := flags.dbPath
	if dbPath == "" {
		dbPath = filepath.Join(abs, engine.DataDirName, "code.db")
	}

	st, err := code.Open(dbPath, abs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer st.Close()

	res, err := code.Index(st, code.IndexOptions{
		Root:     abs,
		MaxFiles: flags.maxFiles,
		NoDoc:    flags.noDoc,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	if flags.jsonOut {
		return printJSON(map[string]any{
			"root":     res.Root,
			"files":    res.Files,
			"symbols":  res.Symbols,
			"edges":    res.Edges,
			"packages": res.Packages,
			"changed":  res.Changed,
			"indexed":  res.Changed,
			"seconds":  res.Duration.Seconds(),
		})
	}
	fmt.Printf("indexed %s\n", res.Root)
	fmt.Printf("  packages  %d\n", res.Packages)
	fmt.Printf("  files     %d\n", res.Files)
	fmt.Printf("  symbols   %d\n", res.Symbols)
	fmt.Printf("  edges     %d\n", res.Edges)
	fmt.Printf("  changed   %d, unchanged %d\n", len(res.Changed), res.Unchanged)
	fmt.Printf("  time      %s\n", res.Duration.Round(time.Millisecond))
	return 0
}

// cmdCodeStatus shows what the index holds.
func cmdCodeStatus(args []string) int {
	fs, flags := newCodeFlagSet("code status")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := openCodeStore(flags.dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer st.Close()

	counts, size, err := st.Counts()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	indexedAt, err := st.Meta("indexed_at")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	packages, err := st.PackageNames()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	if flags.jsonOut {
		return printJSON(map[string]any{
			"root":       st.Root(),
			"database":   st.Path(),
			"symbols":    counts["code_symbols"],
			"edges":      counts["code_edges"],
			"files":      counts["code_files"],
			"packages":   len(packages),
			"bytes":      size,
			"indexed_at": indexedAt,
		})
	}
	fmt.Printf("root      %s\n", st.Root())
	fmt.Printf("database  %s\n", st.Path())
	fmt.Printf("symbols   %d\n", counts["code_symbols"])
	fmt.Printf("edges     %d\n", counts["code_edges"])
	fmt.Printf("files     %d\n", counts["code_files"])
	fmt.Printf("packages  %d\n", len(packages))
	fmt.Printf("size      %s\n", humanSize(size))
	if indexedAt == "" {
		fmt.Println("indexed   never")
	} else {
		fmt.Printf("indexed   %s\n", formatTimestamp(indexedAt))
	}
	return 0
}

// cmdCodeRecall finds symbols by name, signature, or doc comment.
func cmdCodeRecall(args []string) int {
	fs, flags := newCodeFlagSet("code recall")
	limit := fs.Int("limit", code.DefaultExploreLimit, "max symbols")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	query := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(query) == "" {
		fmt.Fprintln(os.Stderr, "error: recall needs a query")
		return 2
	}
	st, err := openCodeStore(flags.dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer st.Close()

	res, err := code.Explore(st, query, *limit)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if flags.jsonOut {
		return printJSON(res)
	}
	if len(res.Symbols) == 0 {
		fmt.Println("no match")
		return 0
	}
	for _, sym := range res.Symbols {
		fmt.Printf("- [%s] %s  %s:%d\n", sym.Kind, sym.Qualified, sym.FilePath, sym.Line)
		if sym.Signature != "" {
			fmt.Printf("  %s\n", sym.Signature)
		}
	}
	return 0
}

// cmdCodeShow shows one symbol with its source.
func cmdCodeShow(args []string) int {
	fs, flags := newCodeFlagSet("code show")
	full := fs.Bool("full", false, "show the whole source of the symbol")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	name := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(name) == "" {
		fmt.Fprintln(os.Stderr, "error: show needs a symbol")
		return 2
	}
	st, err := openCodeStore(flags.dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer st.Close()

	sym, err := st.Resolve(name)
	if err != nil {
		if err == code.ErrNotFound {
			fmt.Fprintf(os.Stderr, "error: no symbol matches %q\n", name)
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	source, err := st.Source(sym)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if *full {
		// The whole file, so the caller sees the context around the symbol.
		source, err = st.FileSource(sym.FilePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	}
	if flags.jsonOut {
		return printJSON(map[string]any{"symbol": sym, "source": source})
	}
	fmt.Printf("%s  %s:%d\n", sym.Qualified, sym.FilePath, sym.Line)
	if sym.Signature != "" {
		fmt.Printf("%s\n", sym.Signature)
	}
	if sym.Doc != "" {
		fmt.Printf("\n%s\n", sym.Doc)
	}
	fmt.Printf("\n%s\n", source)
	return 0
}

// cmdCodeCallers lists what calls a symbol.
func cmdCodeCallers(args []string) int {
	return cmdCodeEdges(args, "code callers", true)
}

// cmdCodeCallees lists what a symbol calls.
func cmdCodeCallees(args []string) int {
	return cmdCodeEdges(args, "code callees", false)
}

// cmdCodeEdges lists the callers or the callees of a symbol.
func cmdCodeEdges(args []string, name string, callers bool) int {
	fs, flags := newCodeFlagSet(name)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	symbol := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(symbol) == "" {
		fmt.Fprintln(os.Stderr, "error:", name, "needs a symbol")
		return 2
	}
	st, err := openCodeStore(flags.dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer st.Close()

	sym, err := st.Resolve(symbol)
	if err != nil {
		if err == code.ErrNotFound {
			fmt.Fprintf(os.Stderr, "error: no symbol matches %q\n", symbol)
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	var hits []code.Hit
	if callers {
		hits, err = st.Callers(sym.ID)
	} else {
		hits, err = st.Callees(sym.ID)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	code.SortHits(hits)

	if flags.jsonOut {
		return printJSON(map[string]any{"symbol": sym, "hits": hits})
	}
	if len(hits) == 0 {
		fmt.Println("none")
		return 0
	}
	for _, hit := range hits {
		fmt.Printf("- %s  %s:%d\n", hit.Symbol.Qualified, hit.Symbol.FilePath, hit.Line)
	}
	return 0
}

// cmdCodeImpact shows what a change to a symbol would affect.
func cmdCodeImpact(args []string) int {
	fs, flags := newCodeFlagSet("code impact")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	symbol := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(symbol) == "" {
		fmt.Fprintln(os.Stderr, "error: code impact needs a symbol")
		return 2
	}
	st, err := openCodeStore(flags.dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer st.Close()

	sym, err := st.Resolve(symbol)
	if err != nil {
		if err == code.ErrNotFound {
			fmt.Fprintf(os.Stderr, "error: no symbol matches %q\n", symbol)
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	impact, err := st.Impact(sym.ID, flags.depth)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	// Group by distance so the reader sees the direct callers first.
	byDepth := map[int][]code.Symbol{}
	for id, depth := range impact {
		affected, err := st.SymbolByID(id)
		if err != nil {
			continue
		}
		byDepth[depth] = append(byDepth[depth], affected)
	}
	depths := make([]int, 0, len(byDepth))
	for d := range byDepth {
		depths = append(depths, d)
	}
	sort.Ints(depths)
	for _, d := range depths {
		sort.Slice(byDepth[d], func(i, j int) bool {
			return byDepth[d][i].Qualified < byDepth[d][j].Qualified
		})
	}

	if flags.jsonOut {
		return printJSON(map[string]any{"symbol": sym, "impact": impact, "by_depth": byDepth})
	}
	if len(impact) == 0 {
		fmt.Println("nothing depends on this symbol")
		return 0
	}
	for _, d := range depths {
		fmt.Printf("depth %d (%d symbols)\n", d, len(byDepth[d]))
		for _, affected := range byDepth[d] {
			fmt.Printf("- %s  %s:%d\n", affected.Qualified, affected.FilePath, affected.Line)
		}
	}
	return 0
}

// cmdCodeFiles lists the indexed files.
func cmdCodeFiles(args []string) int {
	fs, flags := newCodeFlagSet("code files")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := openCodeStore(flags.dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer st.Close()

	paths, err := st.FilePaths()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if flags.jsonOut {
		return printJSON(paths)
	}
	for _, p := range paths {
		fmt.Println(p)
	}
	return 0
}

// mustGetwd returns the working directory.
func mustGetwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

// formatTimestamp renders a unix timestamp as a readable time.
func formatTimestamp(unix string) string {
	var seconds int64
	if _, err := fmt.Sscanf(unix, "%d", &seconds); err != nil {
		return unix
	}
	return time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}
