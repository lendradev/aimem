package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lendradev/aimem/internal/code"
)

// codeRepo builds a small Go repository and returns its root.
func codeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/sample\n\ngo 1.26\n")
	write("lib/lib.go", `package lib

// Greet returns a greeting for name.
func Greet(name string) string {
	return "hello " + name
}
`)
	write("main.go", `package main

import (
	"fmt"

	"example.com/sample/lib"
)

func main() {
	fmt.Println(lib.Greet("world"))
}
`)
	return root
}

// runCodeCLI runs a code command and returns its stdout.
func runCodeCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, _, exit := runCLI(t, args...)
	if exit != 0 {
		t.Fatalf("command %v exited %d", args, exit)
	}
	return out
}

// runCLI runs a CLI command and returns stdout, stderr, and the exit code.
//
// The exit code matters for the code namespace: a missing query has to fail
// with the usage code, not print an error and continue.
func runCLI(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = w, errW
	exit := Run(args)
	w.Close()
	errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr

	outBuf := make([]byte, 64*1024)
	n, _ := r.Read(outBuf)
	errBuf := make([]byte, 64*1024)
	m, _ := errR.Read(errBuf)
	return string(outBuf[:n]), string(errBuf[:m]), exit
}

// The index command must build an index and report what it found.
func TestCodeIndexBuildsIndex(t *testing.T) {
	root := codeRepo(t)
	dbPath := filepath.Join(t.TempDir(), "code.db")

	out := runCodeCLI(t, "code", "index", root, "--db", dbPath)
	if !strings.Contains(out, "indexed") {
		t.Errorf("output does not report the index: %q", out)
	}

	st, err := code.Open(dbPath, root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	counts, _, err := st.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if counts["code_symbols"] == 0 {
		t.Error("index holds no symbol")
	}
	if counts["code_edges"] == 0 {
		t.Error("index holds no edge")
	}
}

// The recall command must find a symbol by name.
func TestCodeRecallFindsSymbol(t *testing.T) {
	root := codeRepo(t)
	dbPath := filepath.Join(t.TempDir(), "code.db")
	runCodeCLI(t, "code", "index", root, "--db", dbPath)

	out := runCodeCLI(t, "code", "recall", "Greet", "--db", dbPath)
	if !strings.Contains(out, "lib.Greet") {
		t.Errorf("output does not name the symbol: %q", out)
	}
}

// The show command must print the source of a symbol.
func TestCodeShowPrintsSource(t *testing.T) {
	root := codeRepo(t)
	dbPath := filepath.Join(t.TempDir(), "code.db")
	runCodeCLI(t, "code", "index", root, "--db", dbPath)

	out := runCodeCLI(t, "code", "show", "Greet", "--db", dbPath)
	if !strings.Contains(out, "func Greet(name string) string") {
		t.Errorf("output does not hold the source: %q", out)
	}
	if !strings.Contains(out, "lib/lib.go") {
		t.Errorf("output does not hold the file: %q", out)
	}
}

// The callers command must list the function that calls a symbol.
func TestCodeCallersListsCaller(t *testing.T) {
	root := codeRepo(t)
	dbPath := filepath.Join(t.TempDir(), "code.db")
	runCodeCLI(t, "code", "index", root, "--db", dbPath)

	out := runCodeCLI(t, "code", "callers", "Greet", "--db", dbPath)
	if !strings.Contains(out, "main.main") {
		t.Errorf("output does not name the caller: %q", out)
	}
}

// The impact command must report what depends on a symbol.
func TestCodeImpactReportsDependents(t *testing.T) {
	root := codeRepo(t)
	dbPath := filepath.Join(t.TempDir(), "code.db")
	runCodeCLI(t, "code", "index", root, "--db", dbPath)

	out := runCodeCLI(t, "code", "impact", "Greet", "--db", dbPath)
	if !strings.Contains(out, "main.main") {
		t.Errorf("output does not name the dependent: %q", out)
	}
}

// The json flag must produce machine readable output.
func TestCodeStatusJSON(t *testing.T) {
	root := codeRepo(t)
	dbPath := filepath.Join(t.TempDir(), "code.db")
	runCodeCLI(t, "code", "index", root, "--db", dbPath)

	out := runCodeCLI(t, "code", "status", "--db", dbPath, "--json")
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if parsed["symbols"].(float64) == 0 {
		t.Error("json output reports no symbol")
	}
}

// An unknown code command must fail with a usage message.
func TestCodeUnknownCommand(t *testing.T) {
	_, _, exit := runCLI(t, "code", "nonsense")
	if exit != 2 {
		t.Errorf("exit code %d, want 2", exit)
	}
}

// A query without a symbol must fail.
func TestCodeRecallNeedsQuery(t *testing.T) {
	_, _, exit := runCLI(t, "code", "recall")
	if exit != 2 {
		t.Errorf("exit code %d, want 2", exit)
	}
}
