// Package code builds and queries a local index of Go source code.
//
// The index lives in its own database next to the memory store, because the
// two have different lifetimes: a code index dies with every commit, while
// memory keeps facts for months. Keeping them apart also means a memory
// prune can never sweep the index away.
package code

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

// Symbol kinds.
const (
	KindFunc  = "func"
	KindType  = "type"
	KindValue = "value"
)

// Edge kinds.
const (
	// EdgeCall is a call to a package level function.
	EdgeCall = "call"
	// EdgeMethod is a call to a method.
	EdgeMethod = "method"
)

// MaxDocBytes bounds the stored doc comment. The doc is searchable context,
// not the source itself, and a long one would dominate the database size.
const MaxDocBytes = 500

// Symbol is one indexed declaration.
type Symbol struct {
	ID        string `json:"id"`
	Pkg       string `json:"pkg"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Qualified string `json:"qualified"`
	FilePath  string `json:"file_path"`
	Line      int    `json:"line"`
	EndLine   int    `json:"end_line"`
	Signature string `json:"signature"`
	Doc       string `json:"doc"`
	Exported  bool   `json:"exported"`
}

// Edge links two symbols: src calls dst.
type Edge struct {
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	Kind     string `json:"kind"`
	FilePath string `json:"file_path"`
	Line     int    `json:"line"`
}

// Hit is an edge with the symbol it points at.
type Hit struct {
	Symbol Symbol `json:"symbol"`
	Line   int    `json:"line"`
}

// FileInfo records one indexed file so the index can report what changed.
type FileInfo struct {
	Path        string `json:"path"`
	ContentHash string `json:"content_hash"`
	Size        int64  `json:"size"`
	ModifiedAt  int64  `json:"modified_at"`
	IndexedAt   int64  `json:"indexed_at"`
}

// ErrNotFound is returned when a symbol or index does not exist.
var ErrNotFound = errors.New("not found")

const schema = `
CREATE TABLE IF NOT EXISTS code_symbols (
  id         TEXT PRIMARY KEY,
  pkg        TEXT NOT NULL,
  kind       TEXT NOT NULL,
  name       TEXT NOT NULL,
  qualified  TEXT NOT NULL,
  file_path  TEXT NOT NULL,
  line       INTEGER NOT NULL,
  end_line   INTEGER NOT NULL,
  signature  TEXT NOT NULL DEFAULT '',
  doc        TEXT NOT NULL DEFAULT '',
  exported   INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS code_edges (
  src       TEXT NOT NULL,
  dst       TEXT NOT NULL,
  kind      TEXT NOT NULL,
  file_path TEXT NOT NULL,
  line      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS code_files (
  path         TEXT PRIMARY KEY,
  content_hash TEXT NOT NULL,
  size         INTEGER NOT NULL,
  modified_at  INTEGER NOT NULL,
  indexed_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS code_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS code_symbols_name ON code_symbols(name);
CREATE INDEX IF NOT EXISTS code_symbols_qualified ON code_symbols(qualified);
CREATE INDEX IF NOT EXISTS code_symbols_file ON code_symbols(file_path);
CREATE INDEX IF NOT EXISTS code_symbols_pkg ON code_symbols(pkg);
CREATE INDEX IF NOT EXISTS code_edges_src ON code_edges(src);
CREATE INDEX IF NOT EXISTS code_edges_dst ON code_edges(dst);

CREATE VIRTUAL TABLE IF NOT EXISTS code_symbols_fts USING fts5(
  name, qualified, signature, doc,
  content='code_symbols', content_rowid='rowid',
  tokenize="porter unicode61 remove_diacritics 2"
);

CREATE TRIGGER IF NOT EXISTS code_symbols_ai AFTER INSERT ON code_symbols BEGIN
  INSERT INTO code_symbols_fts(rowid, name, qualified, signature, doc)
  VALUES (new.rowid, new.name, new.qualified, new.signature, new.doc);
END;

CREATE TRIGGER IF NOT EXISTS code_symbols_ad AFTER DELETE ON code_symbols BEGIN
  INSERT INTO code_symbols_fts(code_symbols_fts, rowid, name, qualified, signature, doc)
  VALUES('delete', old.rowid, old.name, old.qualified, old.signature, old.doc);
END;

CREATE TRIGGER IF NOT EXISTS code_symbols_au AFTER UPDATE ON code_symbols BEGIN
  INSERT INTO code_symbols_fts(code_symbols_fts, rowid, name, qualified, signature, doc)
  VALUES('delete', old.rowid, old.name, old.qualified, old.signature, old.doc);
  INSERT INTO code_symbols_fts(rowid, name, qualified, signature, doc)
  VALUES (new.rowid, new.name, new.qualified, new.signature, new.doc);
END;
`

// Store is the code index database.
type Store struct {
	db   *sql.DB
	path string
	root string
}

// Open opens or creates the index at path.
//
// The root is the project directory the index belongs to; file paths inside
// the database are relative to it. An empty root is read from the index
// itself, because the index knows which project it was built from. That
// lets a caller open the database by path alone.
func Open(path, root string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create dir %s: %w", dir, err)
		}
	}
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=auto_vacuum(INCREMENTAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA auto_vacuum=INCREMENTAL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("set auto_vacuum: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if _, err := db.Exec(`PRAGMA synchronous=NORMAL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("set synchronous: %w", err)
	}
	st := &Store{db: db, path: path, root: root}
	if root == "" {
		stored, err := st.Meta("root")
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("read index root: %w", err)
		}
		st.root = stored
	}
	return st, nil
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// Root returns the project directory the index belongs to.
func (s *Store) Root() string { return s.root }

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Exists reports whether the index holds any symbol.
//
// The database file is created when the store opens, so the presence of the
// file says nothing. The rows do.
func (s *Store) Exists() bool {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM code_symbols`).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// Wipe clears every indexed row. The index is rebuilt as a whole, because a
// changed file can resolve call sites in files that did not change.
func (s *Store) Wipe() error {
	for _, stmt := range []string{
		`DELETE FROM code_symbols`,
		`DELETE FROM code_edges`,
		`DELETE FROM code_files`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

// InsertSymbols stores the symbols of one package.
func (s *Store) InsertSymbols(symbols []Symbol) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO code_symbols
		(id, pkg, kind, name, qualified, file_path, line, end_line, signature, doc, exported)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, sym := range symbols {
		if _, err := stmt.Exec(sym.ID, sym.Pkg, sym.Kind, sym.Name, sym.Qualified,
			sym.FilePath, sym.Line, sym.EndLine, sym.Signature, sym.Doc, boolToInt(sym.Exported)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// InsertEdges stores the call edges of one package.
func (s *Store) InsertEdges(edges []Edge) error {
	if len(edges) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO code_edges (src, dst, kind, file_path, line) VALUES (?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range edges {
		if _, err := stmt.Exec(e.Src, e.Dst, e.Kind, e.FilePath, e.Line); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// InsertFiles records the state of the indexed files.
func (s *Store) InsertFiles(files []FileInfo) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO code_files (path, content_hash, size, modified_at, indexed_at) VALUES (?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range files {
		if _, err := stmt.Exec(f.Path, f.ContentHash, f.Size, f.ModifiedAt, f.IndexedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetMeta stores one key of index level metadata.
func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO code_meta (key, value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// Meta reads one key of index level metadata. A missing key reads as empty.
func (s *Store) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM code_meta WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// PreviousFiles returns the file hashes of the last index run, so a rebuild
// can report which files changed.
func (s *Store) PreviousFiles() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT path, content_hash FROM code_files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var p, h string
		if err := rows.Scan(&p, &h); err != nil {
			return nil, err
		}
		out[p] = h
	}
	return out, rows.Err()
}

// SymbolByID returns one symbol.
func (s *Store) SymbolByID(id string) (Symbol, error) {
	row := s.db.QueryRow(`SELECT id, pkg, kind, name, qualified, file_path, line, end_line, signature, doc, exported
		FROM code_symbols WHERE id=?`, id)
	sym, err := scanSymbol(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Symbol{}, ErrNotFound
	}
	return sym, err
}

// Resolve finds the symbol a user meant by a short name.
//
// The lookup is forgiving on purpose: an agent will type "Remember" or
// "engine.Remember", not the full import path. An exact qualified name wins,
// then a unique name match, then a prefix match.
//
// Only one query runs at a time: the store holds a single connection, so a
// second open cursor would block forever.
func (s *Store) Resolve(query string) (Symbol, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return Symbol{}, ErrNotFound
	}
	found, err := s.querySymbols(`SELECT id, pkg, kind, name, qualified, file_path, line, end_line, signature, doc, exported
		FROM code_symbols WHERE qualified=? OR name=? ORDER BY exported DESC, id LIMIT 4`, query, query)
	if err != nil {
		return Symbol{}, err
	}
	if len(found) == 1 {
		return found[0], nil
	}
	if len(found) > 1 {
		// An exact qualified name is still the best answer when both an
		// exported and an unexported symbol share a name.
		for _, sym := range found {
			if sym.Qualified == query {
				return sym, nil
			}
		}
		return found[0], nil
	}

	// Fall back to a suffix match on the qualified name, then a prefix match
	// on the bare name.
	found, err = s.querySymbols(`SELECT id, pkg, kind, name, qualified, file_path, line, end_line, signature, doc, exported
		FROM code_symbols WHERE qualified LIKE ? ORDER BY exported DESC, id LIMIT 4`, "%."+query)
	if err != nil {
		return Symbol{}, err
	}
	if len(found) > 0 {
		return found[0], nil
	}

	found, err = s.querySymbols(`SELECT id, pkg, kind, name, qualified, file_path, line, end_line, signature, doc, exported
		FROM code_symbols WHERE name LIKE ? ORDER BY exported DESC, id LIMIT 4`, query+"%")
	if err != nil {
		return Symbol{}, err
	}
	if len(found) == 0 {
		return Symbol{}, ErrNotFound
	}
	return found[0], nil
}

// querySymbols runs one symbol query and collects the rows.
func (s *Store) querySymbols(query string, args ...any) ([]Symbol, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		sym, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sym)
	}
	return out, rows.Err()
}

// Search finds symbols whose name, qualified name, signature, or doc matches
// the FTS expression.
func (s *Store) Search(match string, limit int) ([]Symbol, error) {
	if match == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT s.id, s.pkg, s.kind, s.name, s.qualified, s.file_path, s.line, s.end_line,
		s.signature, s.doc, s.exported
		FROM code_symbols_fts JOIN code_symbols s ON s.rowid = code_symbols_fts.rowid
		WHERE code_symbols_fts MATCH ? ORDER BY bm25(code_symbols_fts) LIMIT ?`, match, limit*5)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		sym, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sym)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Callers returns the symbols that call the given symbol.
func (s *Store) Callers(id string) ([]Hit, error) {
	return s.edgeQuery(`SELECT s.id, s.pkg, s.kind, s.name, s.qualified, s.file_path, s.line, s.end_line,
		s.signature, s.doc, s.exported, e.line
		FROM code_edges e JOIN code_symbols s ON s.id = e.src
		WHERE e.dst = ? ORDER BY s.qualified, e.line`, id)
}

// Callees returns the symbols the given symbol calls.
func (s *Store) Callees(id string) ([]Hit, error) {
	return s.edgeQuery(`SELECT s.id, s.pkg, s.kind, s.name, s.qualified, s.file_path, s.line, s.end_line,
		s.signature, s.doc, s.exported, e.line
		FROM code_edges e JOIN code_symbols s ON s.id = e.dst
		WHERE e.src = ? ORDER BY s.qualified, e.line`, id)
}

func (s *Store) edgeQuery(query, id string) ([]Hit, error) {
	rows, err := s.db.Query(query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var (
			sym      Symbol
			exported int
			line     int
		)
		if err := rows.Scan(&sym.ID, &sym.Pkg, &sym.Kind, &sym.Name, &sym.Qualified, &sym.FilePath,
			&sym.Line, &sym.EndLine, &sym.Signature, &sym.Doc, &exported, &line); err != nil {
			return nil, err
		}
		sym.Exported = exported != 0
		out = append(out, Hit{Symbol: sym, Line: line})
	}
	return out, rows.Err()
}

// Impact returns the symbols affected by a change to the given symbol,
// mapped to the number of steps away they are.
//
// The walk follows callers, so the result is the set of code that would need
// to be checked when the symbol changes.
func (s *Store) Impact(id string, depth int) (map[string]int, error) {
	if depth <= 0 {
		depth = 2
	}
	visited := map[string]int{id: 0}
	frontier := []string{id}
	for d := 1; d <= depth && len(frontier) > 0; d++ {
		var next []string
		for _, cur := range frontier {
			rows, err := s.db.Query(`SELECT DISTINCT src FROM code_edges WHERE dst = ?`, cur)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var src string
				if err := rows.Scan(&src); err != nil {
					rows.Close()
					return nil, err
				}
				if _, seen := visited[src]; seen {
					continue
				}
				visited[src] = d
				next = append(next, src)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
		frontier = next
	}
	delete(visited, id)
	return visited, nil
}

// FilePaths returns the indexed file paths, sorted.
func (s *Store) FilePaths() ([]string, error) {
	rows, err := s.db.Query(`SELECT path FROM code_files ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Counts reports how much the index holds.
func (s *Store) Counts() (map[string]int, int64, error) {
	out := map[string]int{}
	for _, t := range []string{"code_symbols", "code_edges", "code_files"} {
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM ` + t).Scan(&n); err != nil {
			return nil, 0, err
		}
		out[t] = n
	}
	var size int64
	if fi, err := os.Stat(s.path); err == nil {
		size = fi.Size()
	}
	return out, size, nil
}

// resolve turns an indexed relative path into an absolute one.
//
// The path comes from the database, so it is checked against the root before
// it is read. An index that names a file outside its own project must not be
// able to make the tool read it.
func (s *Store) resolve(rel string) (string, error) {
	if s.root == "" {
		return "", errors.New("the index has no project root")
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the project", rel)
	}
	full := filepath.Join(s.root, clean)
	absRoot, err := filepath.Abs(s.root)
	if err != nil {
		return "", err
	}
	absFull, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	if absFull != absRoot && !strings.HasPrefix(absFull, absRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the project", rel)
	}
	return absFull, nil
}

// Source reads the source of a symbol from disk, so the index never stores a
// second copy of the code.
func (s *Store) Source(sym Symbol) (string, error) {
	path, err := s.resolve(sym.FilePath)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	start := sym.Line - 1
	end := sym.EndLine
	if start < 0 {
		start = 0
	}
	if end > len(lines) {
		end = len(lines)
	}
	if start >= len(lines) {
		return "", fmt.Errorf("%s has no line %d", sym.FilePath, sym.Line)
	}
	return strings.Join(lines[start:end], "\n"), nil
}

// FileSource reads a whole indexed file from disk, so the index never
// stores a second copy of the code.
func (s *Store) FileSource(rel string) (string, error) {
	path, err := s.resolve(rel)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// PackageNames returns the indexed package paths, sorted.
func (s *Store) PackageNames() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT pkg FROM code_symbols ORDER BY pkg`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SortHits orders hits by qualified name so the output is stable.
func SortHits(hits []Hit) {
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Symbol.Qualified != hits[j].Symbol.Qualified {
			return hits[i].Symbol.Qualified < hits[j].Symbol.Qualified
		}
		return hits[i].Line < hits[j].Line
	})
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSymbol(row rowScanner) (Symbol, error) {
	var (
		sym      Symbol
		exported int
	)
	if err := row.Scan(&sym.ID, &sym.Pkg, &sym.Kind, &sym.Name, &sym.Qualified, &sym.FilePath,
		&sym.Line, &sym.EndLine, &sym.Signature, &sym.Doc, &exported); err != nil {
		return Symbol{}, err
	}
	sym.Exported = exported != 0
	return sym, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
