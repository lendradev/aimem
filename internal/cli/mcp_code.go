package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lendradev/aimem/internal/code"
	"github.com/lendradev/aimem/internal/engine"
)

// codeToolDefs returns the MCP tools that answer questions about the code.
//
// Only two tools are exposed. A longer menu of narrow tools measurably
// misleads agents into picking the wrong one, and everything the narrow
// tools would return already arrives inside code_explore.
func codeToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "code_explore",
			Description: "Answer a question about the Go source of the current project in one call. Returns the matching symbols with their source grouped by file, who calls them, and what a change would affect. Use this instead of grep plus Read when you need to understand how something works or what depends on it.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "A symbol name, a phrase about what the code does, or a file name."},
					"path":  map[string]any{"type": "string", "description": "Project directory to query, optional. Defaults to the current project."},
					"limit": map[string]any{"type": "integer", "description": "Max symbols to return, default 20."},
				},
				"required": []string{"query"},
			},
			Annotations: map[string]any{
				"readOnlyHint":    true,
				"destructiveHint": false,
				"openWorldHint":   false,
			},
		},
		{
			Name:        "code_index",
			Description: "Build or refresh the index of the Go source in the project. Run this after the code changed, otherwise the index describes code that no longer exists.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":      map[string]any{"type": "string", "description": "Project directory to index, optional. Defaults to the current project."},
					"max_files": map[string]any{"type": "integer", "description": "Cap how many files are indexed, optional."},
					"no_doc":    map[string]any{"type": "boolean", "description": "Leave doc comments out of the index, optional."},
				},
			},
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": false,
				"openWorldHint":   false,
			},
		},
	}
}

// callCodeTool runs one code tool.
//
// The store is opened per call, because the project the agent works in is
// not known when the server starts.
func callCodeTool(name string, args json.RawMessage) (any, error) {
	switch name {
	case "code_explore":
		var a struct {
			Query string `json:"query"`
			Path  string `json:"path"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, engine.ValidationError{Message: "invalid arguments: " + err.Error()}
		}
		if strings.TrimSpace(a.Query) == "" {
			return nil, engine.ValidationError{Message: "query is required"}
		}
		st, err := openCodeStoreAt(a.Path, "")
		if err != nil {
			return nil, err
		}
		defer st.Close()
		if !st.Exists() {
			return nil, engine.ValidationError{Message: "no code index for this project. Run `aimem code index` first, or call the code_index tool."}
		}
		res, err := code.Explore(st, a.Query, a.Limit)
		if err != nil {
			return nil, err
		}
		return toolText(formatExplore(st, res)), nil

	case "code_index":
		var a struct {
			Path     string `json:"path"`
			MaxFiles int    `json:"max_files"`
			NoDoc    bool   `json:"no_doc"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, engine.ValidationError{Message: "invalid arguments: " + err.Error()}
		}
		root, dbPath, err := codePaths(a.Path, "")
		if err != nil {
			return nil, err
		}
		st, err := code.Open(dbPath, root)
		if err != nil {
			return nil, err
		}
		defer st.Close()
		res, err := code.Index(st, code.IndexOptions{
			Root:     root,
			MaxFiles: a.MaxFiles,
			NoDoc:    a.NoDoc,
		})
		if err != nil {
			return nil, err
		}
		return toolText(fmt.Sprintf("indexed %s: %d packages, %d files, %d symbols, %d edges (%d files changed) in %s",
			res.Root, res.Packages, res.Files, res.Symbols, res.Edges, len(res.Changed),
			res.Duration.Round(1e6))), nil
	}
	return nil, fmt.Errorf("unknown tool %q", name)
}

// maxExploreSourceLines bounds how many lines of one symbol's source the
// explore answer carries.
//
// The source is what makes the answer useful, but a long function would
// flood the context. The cut is marked so the caller knows to ask for the
// rest, the same way a truncated memory body is marked.
const maxExploreSourceLines = 60

// formatExplore renders the answer to a code question.
//
// The layout follows what an agent needs to make the next decision: the
// source of the symbols first, then who depends on them, then the radius of
// the change.
func formatExplore(st *code.Store, res code.ExploreResult) string {
	if len(res.Symbols) == 0 {
		return fmt.Sprintf("no symbol matches %q in the index (index age %s)", res.Query, res.IndexAge)
	}
	var b strings.Builder
	if res.IndexAge != "unknown" {
		fmt.Fprintf(&b, "index age %s\n\n", res.IndexAge)
	}

	// Group the symbols by file, so the reader sees whole files rather than
	// a flat list of scattered matches.
	byFile := map[string][]code.Symbol{}
	var order []string
	for _, sym := range res.Symbols {
		if _, seen := byFile[sym.FilePath]; !seen {
			order = append(order, sym.FilePath)
		}
		byFile[sym.FilePath] = append(byFile[sym.FilePath], sym)
	}

	for _, path := range order {
		fmt.Fprintf(&b, "%s\n", path)
		for _, sym := range byFile[path] {
			fmt.Fprintf(&b, "  %s  (%s, line %d)\n", sym.Qualified, sym.Kind, sym.Line)
			if sym.Signature != "" {
				fmt.Fprintf(&b, "    %s\n", sym.Signature)
			}
			source, err := st.Source(sym)
			if err != nil {
				continue
			}
			lines := strings.Split(source, "\n")
			truncated := false
			if len(lines) > maxExploreSourceLines {
				lines = lines[:maxExploreSourceLines]
				truncated = true
			}
			for _, line := range lines {
				fmt.Fprintf(&b, "    %s\n", line)
			}
			if truncated {
				fmt.Fprintf(&b, "    (truncated, run `aimem code show %s` for the rest)\n", sym.Qualified)
			}
		}
		b.WriteString("\n")
	}

	if len(res.Callers) > 0 {
		fmt.Fprintf(&b, "called by (%d):\n", len(res.Callers))
		for _, hit := range res.Callers {
			fmt.Fprintf(&b, "- %s  %s:%d\n", hit.Symbol.Qualified, hit.Symbol.FilePath, hit.Line)
		}
		b.WriteString("\n")
	}

	if len(res.Impact) > 0 {
		byDepth := map[int][]string{}
		for id, depth := range res.Impact {
			byDepth[depth] = append(byDepth[depth], id)
		}
		depths := make([]int, 0, len(byDepth))
		for d := range byDepth {
			depths = append(depths, d)
		}
		sort.Ints(depths)
		fmt.Fprintf(&b, "affected by a change here (%d symbols):\n", len(res.Impact))
		for _, d := range depths {
			for _, id := range byDepth[d] {
				affected, err := st.SymbolByID(id)
				if err != nil {
					continue
				}
				fmt.Fprintf(&b, "- depth %d: %s  %s:%d\n", d, affected.Qualified, affected.FilePath, affected.Line)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// codePaths resolves the project root and the code database path.
//
// An explicit path wins over the current project, so one agent session can
// query a second repository.
func codePaths(path, dbOverride string) (root string, dbPath string, err error) {
	if path == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", "", err
		}
		path, err = engine.ResolveScope(wd)
		if err != nil {
			return "", "", err
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	if dbOverride != "" {
		return abs, dbOverride, nil
	}
	return abs, filepath.Join(abs, engine.DataDirName, "code.db"), nil
}

// openCodeStoreAt opens the code index of a project.
func openCodeStoreAt(path, dbOverride string) (*code.Store, error) {
	root, dbPath, err := codePaths(path, dbOverride)
	if err != nil {
		return nil, err
	}
	return code.Open(dbPath, root)
}
