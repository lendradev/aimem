package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lendradev/aimem/internal/idgen"
	"github.com/lendradev/aimem/internal/memory"
	"github.com/lendradev/aimem/internal/score"
	"github.com/lendradev/aimem/internal/store"
)

const (
	// DefaultTokenBudget caps the approximate token cost of one recall result.
	DefaultTokenBudget = 600
	// DefaultLimit caps how many items one recall returns.
	DefaultLimit = 5
	// MaxBodyBytes is the hard cap for an item body.
	MaxBodyBytes = 32 * 1024
	// MaxTitleBytes is the hard cap for an item title.
	MaxTitleBytes = 120
	// MaxTags is the hard cap for tags on one item.
	MaxTags = 8
	// StaleDays is how long a non fundamental item survives without being
	// recalled before prune treats it as stale memory.
	StaleDays = 5 * 365
)

// Engine holds both scopes and exposes the operations the CLI and MCP server need.
type Engine struct {
	Global  *store.Store
	Project *store.Store
	Now     func() time.Time

	projectResolver func() (*store.Store, error)
	mu              sync.Mutex
}

func NewEngine(global, project *store.Store) *Engine {
	return &Engine{Global: global, Project: project, Now: time.Now}
}

func (e *Engine) SetProjectResolver(resolver func() (*store.Store, error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.projectResolver = resolver
}

func (e *Engine) ensureProject() (*store.Store, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Project != nil {
		return e.Project, nil
	}
	if e.projectResolver == nil {
		return nil, ErrNoProjectScope
	}
	st, err := e.projectResolver()
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, ErrNoProjectScope
	}
	e.Project = st
	return st, nil
}

func (e *Engine) optionalProject() *store.Store {
	st, err := e.ensureProject()
	if err != nil {
		return nil
	}
	return st
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

// Store returns the store for a scope.
func (e *Engine) Store(scope string) (*store.Store, error) {
	switch scope {
	case memory.ScopeGlobal:
		if e.Global == nil {
			return nil, errors.New("global scope is not available")
		}
		return e.Global, nil
	case memory.ScopeProject:
		st, err := e.ensureProject()
		if err != nil {
			return nil, err
		}
		return st, nil
	}
	return nil, fmt.Errorf("unknown scope %q", scope)
}

// ErrNoProjectRoot means no project marker was found in the starting
// directory or any parent, so there is no project scope to use.
var ErrNoProjectRoot = errors.New("no project root found")

// ValidationError marks a rejected input. A caller that talks to a language
// model can tell the model to fix the arguments and try again, because the
// same call with the same arguments will never succeed.
type ValidationError struct {
	Message string
}

func (e ValidationError) Error() string { return e.Message }

// invalid builds a ValidationError.
func invalid(format string, args ...any) error {
	return ValidationError{Message: fmt.Sprintf(format, args...)}
}

// ErrNoProjectScope is returned when a command needs the project scope but
// no project root could be located.
var ErrNoProjectScope = errors.New("project scope is not available: no .git, go.mod, package.json, pyproject.toml, Cargo.toml or .aimem found in this directory or any parent; set AI_MEMORY_PROJECT to the project root or restart the MCP server so it resolves the project scope again")

// ResolveScope finds the project root by walking up for .git, then go.mod,
// then a memory data directory. When the current directory has a
// workspace/ subdirectory that is itself a repository, that subdirectory
// wins, because this project's layout keeps the git repository in workspace/
// while the project root stays outside it.
//
// It reports ErrNoProjectRoot when no marker exists anywhere. Callers must
// treat that as "there is no project scope", not as a failure to fall back
// to the current directory: falling back made every unrelated directory
// grow its own database.
func ResolveScope(startDir string) (string, error) {
	return resolveScope(startDir, DataDirName)
}

func resolveScope(startDir, dataDir string) (string, error) {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", err
	}
	if inner := filepath.Join(dir, "workspace"); isRepoRoot(inner, dataDir) {
		return inner, nil
	}
	for {
		if isRepoRoot(dir, dataDir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNoProjectRoot
		}
		dir = parent
	}
}

func isRepoRoot(dir, dataDir string) bool {
	// The legacy directory name counts as a marker too. A store left over
	// from before the rename is still a project anchor, and dropping it
	// would strand that data where it cannot be reached.
	for _, marker := range []string{".git", "go.mod", "package.json", "pyproject.toml", "Cargo.toml", dataDir, legacyDataDirName} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

// DataDirName is the directory that holds a scope's database.
const DataDirName = ".aimem"

// ProjectStoreDirName is the directory inside the global data directory that
// holds the per project stores.
const ProjectStoreDirName = "project-memory"

// legacyDataDirName is the directory name used before the rename. Its
// presence marks an existing store that has not been migrated yet.
const legacyDataDirName = ".ai-memory"

// Aliases are the alternative names this tool is installed under. The alias
// decides the data directory name and the label shown in output, so a user
// who installs it as "ai-memory" gets ".ai-memory" instead of ".aimem".
var Aliases = []string{
	"aimem",
	"ai-memory",
	"aimemory",
	"ai-memory-cli",
	"aimem-cli",
}

// Alias returns the canonical alias for a binary name. It reports false when
// the name is not one of the known aliases.
func Alias(binaryName string) (string, bool) {
	base := strings.ToLower(filepath.Base(binaryName))
	// Strip a .exe suffix so Windows resolves the same alias.
	base = strings.TrimSuffix(base, ".exe")
	for _, a := range Aliases {
		if base == a {
			return a, true
		}
	}
	return "", false
}

// DataDirFor returns the data directory name for an alias.
//
// Every alias uses the same ".aimem" directory. The alias only changes the
// name the tool is invoked as, never where data lives. A different directory
// per alias would split the user's memory across installs, which is exactly
// what this tool is meant to avoid.
func DataDirFor(alias string) string {
	return DataDirName
}

// DefaultPaths returns the global and project database paths.
//
// The project path is empty when no project root could be located. An empty
// project path means "no project scope", and the caller must not create a
// database for it.
func DefaultPaths(startDir string) (globalPath, projectPath string, err error) {
	return defaultPaths(startDir, DataDirName)
}

// DefaultPathsFor returns the database paths for a given data directory name.
func DefaultPathsFor(startDir, dataDir string) (globalPath, projectPath string, err error) {
	return defaultPaths(startDir, dataDir)
}

func defaultPaths(startDir, dataDir string) (globalPath, projectPath string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", fmt.Errorf("locate home dir: %w", err)
	}
	globalHome := os.Getenv("AI_MEMORY_HOME")
	globalParent := home
	if globalHome == "" {
		globalHome = filepath.Join(home, dataDir)
	} else {
		globalParent = filepath.Dir(globalHome)
	}
	root, rootErr := resolveScope(startDir, dataDir)
	if rootErr != nil && !errors.Is(rootErr, ErrNoProjectRoot) {
		return "", "", rootErr
	}
	// The override names the directory that holds the project store, and it
	// is used as it is: the user picked that path on purpose.
	projectDir := os.Getenv("AI_MEMORY_PROJECT")
	derived := false
	if projectDir == "" {
		if rootErr != nil {
			// No project root. The project scope does not exist, so there is
			// no project path to report.
			projectPath = ""
			root = ""
		} else {
			dir, err := ProjectScopeDir(globalHome, root)
			if err != nil {
				return "", "", err
			}
			projectDir = dir
			derived = true
		}
	}
	if err := migrateLegacyScope(globalHome, globalParent, dataDir); err != nil {
		return "", "", err
	}
	globalPath = filepath.Join(globalHome, "data.db")
	if projectDir == "" {
		return globalPath, "", nil
	}
	if derived {
		absHome, err := filepath.Abs(home)
		if err != nil {
			return "", "", err
		}
		if root == absHome {
			// The home directory is not a project. Treating it as one would
			// give the project scope a store of its own for no reason.
			return globalPath, "", nil
		}
	}
	projectPath = filepath.Join(projectDir, "data.db")
	if projectPath == globalPath {
		// The project root resolved to the home directory, so both scopes
		// would point at the same file. Two stores on one database corrupt
		// the scope separation, so the project scope is dropped instead.
		return globalPath, "", nil
	}
	return globalPath, projectPath, nil
}

// migrateProjectStore moves a project store that still lives inside the
// project folder to the global data directory.
//
// The old location was <project-root>/.aimem/data.db. The new location is
// derived from the project id, so the move happens exactly once. The
// write ahead log sidecar moves with the database, because a database
// without its log loses the transactions that were not yet checkpointed.
//
// The move is skipped when the new store already exists, and when the old
// one does not exist, so it never overwrites data.
func migrateProjectStore(root, projectDir, dataDir string) error {
	// The legacy directory name is renamed first, so the project keeps the
	// marker that tells the resolver where the project root is.
	legacyDir := filepath.Join(root, legacyDataDirName)
	currentDir := filepath.Join(root, dataDir)
	if _, err := os.Stat(legacyDir); err == nil {
		if _, err := os.Stat(currentDir); err != nil {
			if err := os.Rename(legacyDir, currentDir); err != nil {
				return fmt.Errorf("migrate %s to %s: %w", legacyDir, currentDir, err)
			}
		}
	}
	oldPath := filepath.Join(currentDir, "data.db")
	if _, err := os.Stat(oldPath); err != nil {
		return nil
	}
	newPath := filepath.Join(projectDir, "data.db")
	if _, err := os.Stat(newPath); err == nil {
		return nil
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", projectDir, err)
	}
	for _, name := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		src := filepath.Join(currentDir, name)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := moveFile(src, filepath.Join(projectDir, name)); err != nil {
			return fmt.Errorf("migrate %s to %s: %w", src, projectDir, err)
		}
	}
	// The directory itself stays. It marks the project root, and it may
	// still hold the code index, which belongs to the checkout.
	return nil
}

// moveFile moves a file, and falls back to a copy when the source and the
// destination sit on different filesystems.
//
// A project checkout can live on an external volume while the home
// directory sits on the internal one, and a rename across that boundary
// fails with EXDEV.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return err
	}
	return os.Remove(src)
}

// migrateLegacyScope renames <parent>/.ai-memory to <parent>/<dataDir> when
// the new name is not taken. The parent is the home directory for the global
// scope and the project root for the project scope. The migration is skipped
// when an environment override points somewhere else, so a custom path is
// never touched.
func migrateLegacyScope(dir, parent, dataDir string) error {
	if dir != filepath.Join(parent, dataDir) {
		return nil
	}
	legacy := filepath.Join(parent, legacyDataDirName)
	current := filepath.Join(parent, dataDir)
	if _, err := os.Stat(current); err == nil {
		return nil
	}
	if _, err := os.Stat(legacy); err != nil {
		return nil
	}
	if err := os.Rename(legacy, current); err != nil {
		return fmt.Errorf("migrate %s to %s: %w", legacy, current, err)
	}
	return nil
}

// DuplicateThreshold is the similarity above which two items are considered
// to say the same thing.
const DuplicateThreshold = 0.75

// RememberOptions controls one remember call.
type RememberOptions struct {
	Scope  string
	Kind   string
	Title  string
	Body   string
	Tags   []string
	Source string
	// AllowDuplicate stores the item even when a near-identical one exists.
	AllowDuplicate bool
	// Fundamental marks knowledge that stays valid across projects and years.
	// Prune never drops it.
	Fundamental bool
}

// RememberResult reports what happened to a remember call.
type RememberResult struct {
	Item memory.Item
	// DuplicateOf is set when an existing item says the same thing.
	DuplicateOf *memory.Item
	// DuplicateScore is how similar the duplicate is, from 0 to 1.
	DuplicateScore float64
}

// Remember stores a new item.
//
// When a similar item already exists in the scope, the call reports the
// duplicate instead of storing a second copy, unless duplicates are allowed.
// This keeps the store small, which is the whole point of the tool.
func (e *Engine) Remember(opts RememberOptions) (RememberResult, error) {
	var res RememberResult
	scope := opts.Scope
	kind := opts.Kind
	title := strings.TrimSpace(opts.Title)
	body := opts.Body
	tags := opts.Tags
	source := opts.Source

	if !memory.Kind(kind).Valid() {
		return res, invalid("invalid kind %q", kind)
	}
	if title == "" {
		return res, invalid("title is required")
	}
	if len(title) > MaxTitleBytes {
		return res, invalid("title exceeds %d bytes", MaxTitleBytes)
	}
	if len(body) > MaxBodyBytes {
		return res, invalid("body exceeds %d bytes", MaxBodyBytes)
	}
	if len(tags) > MaxTags {
		return res, invalid("at most %d tags allowed", MaxTags)
	}
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" {
			continue
		}
		clean = append(clean, t)
	}
	now := e.now()
	it := memory.Item{
		ID:          idgen.New(),
		Kind:        memory.Kind(kind),
		Title:       title,
		Body:        body,
		Tags:        clean,
		Scope:       scope,
		Source:      source,
		Status:      memory.StatusTentative,
		CreatedAt:   now,
		UpdatedAt:   now,
		LastUsed:    now,
		Fundamental: opts.Fundamental,
	}
	st, err := e.Store(scope)
	if err != nil {
		if scope == memory.ScopeProject {
			return res, ErrNoProjectScope
		}
		return res, err
	}

	if !opts.AllowDuplicate {
		if dup, sim := e.findDuplicate(title, body, it.ID); dup != nil {
			res.DuplicateOf = dup
			res.DuplicateScore = sim
			return res, nil
		}
	}

	if err := st.Insert(it); err != nil {
		return res, err
	}
	res.Item = it
	return res, nil
}

// findDuplicate looks for an existing item that says the same thing as the
// new one. The project scope is checked first, then the global scope, so a
// project item wins over a global one.
//
// Both scopes are searched because one fact stored in both scopes would
// otherwise come back twice from a single recall.
// Token sets are built once per item, so a large body is tokenized once
// instead of once per comparison.
func (e *Engine) findDuplicate(title, body, excludeID string) (*memory.Item, float64) {
	newTokens := score.TokenSet(title + " " + body)
	var best *memory.Item
	bestScore := 0.0
	for _, s := range []string{memory.ScopeProject, memory.ScopeGlobal} {
		st, err := e.Store(s)
		if err != nil {
			continue
		}
		existing, err := st.List(s)
		if err != nil {
			continue
		}
		for i := range existing {
			if existing[i].ID == excludeID {
				continue
			}
			sim := score.SetDuplicateScore(newTokens, score.TokenSet(existing[i].Title+" "+existing[i].Body))
			if sim > bestScore {
				bestScore = sim
				best = &existing[i]
			}
		}
	}
	if bestScore < DuplicateThreshold {
		return nil, 0
	}
	return best, bestScore
}

// Show returns one item by id, looking in the project scope first.
func (e *Engine) Show(id string) (memory.Item, error) {
	if project := e.optionalProject(); project != nil {
		if it, err := project.Get(id); err == nil {
			return it, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return memory.Item{}, err
		}
	}
	if e.Global != nil {
		it, err := e.Global.Get(id)
		if errors.Is(err, store.ErrNotFound) {
			return memory.Item{}, store.ErrNotFound
		}
		return it, err
	}
	return memory.Item{}, store.ErrNotFound
}

// Mark sets or clears the fundamental flag on existing items. Fundamental
// items survive prune no matter how old they are.
func (e *Engine) Mark(ids []string, fundamental bool) (int, error) {
	marked := 0
	for _, id := range ids {
		it, err := e.Show(id)
		if err != nil {
			return marked, err
		}
		st, err := e.Store(it.Scope)
		if err != nil {
			return marked, err
		}
		it.Fundamental = fundamental
		it.UpdatedAt = e.now()
		if err := st.Update(it); err != nil {
			return marked, err
		}
		marked++
	}
	return marked, nil
}

// Forget removes items by id. It never touches the global store implicitly.
func (e *Engine) Forget(ids []string) (int, error) {
	removed := 0
	for _, id := range ids {
		found := false
		for _, st := range []*store.Store{e.optionalProject(), e.Global} {
			if st == nil {
				continue
			}
			err := st.Delete(id)
			if err == nil {
				found = true
				removed++
				break
			}
			if !errors.Is(err, store.ErrNotFound) {
				return removed, err
			}
		}
		if !found {
			return removed, fmt.Errorf("item %s not found", id)
		}
	}
	return removed, nil
}

// Feedback records an outcome signal for an item and refreshes its score and status.
func (e *Engine) Feedback(id string, outcome memory.Outcome, correction, source string) (memory.Item, error) {
	if !outcome.Valid() {
		return memory.Item{}, invalid("invalid outcome %q", outcome)
	}
	it, err := e.Show(id)
	if err != nil {
		return memory.Item{}, err
	}
	st, err := e.Store(it.Scope)
	if err != nil {
		return memory.Item{}, err
	}
	now := e.now()
	if err := st.AddSignal(memory.Signal{
		ItemID:     id,
		Outcome:    outcome,
		Correction: correction,
		Source:     source,
		At:         now,
	}); err != nil {
		return memory.Item{}, err
	}
	signals, err := st.Signals(id)
	if err != nil {
		return memory.Item{}, err
	}
	it.Score = score.TotalScore(signals, it.UseCount, it.LastUsed, now)
	it.Status = score.DeriveStatus(signals)
	it.UpdatedAt = now
	if err := st.Update(it); err != nil {
		return memory.Item{}, err
	}
	return it, nil
}

// RecallResult is one item in a recall response.
type RecallResult struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Status    string   `json:"status"`
	Score     float64  `json:"score"`
	Scope     string   `json:"scope"`
	Truncated bool     `json:"truncated,omitempty"`
	// Fundamental marks knowledge that survives prune.
	Fundamental bool `json:"fundamental,omitempty"`
}

// RecallOptions controls one recall call.
type RecallOptions struct {
	Query           string
	Scope           string
	Kinds           []string
	Limit           int
	TokenBudget     int
	IncludeDeadEnds bool
	Full            bool
}

// Recall searches both scopes and returns the best items within the token budget.
func (e *Engine) Recall(opts RecallOptions) ([]RecallResult, error) {
	if opts.Limit <= 0 {
		opts.Limit = DefaultLimit
	}
	if opts.TokenBudget <= 0 {
		opts.TokenBudget = DefaultTokenBudget
	}
	match := store.FTS5Match(opts.Query)
	if match == "" {
		return nil, nil
	}

	type candidate struct {
		item memory.Item
		lex  float64
	}
	var cands []candidate

	scopes := []string{}
	switch opts.Scope {
	case memory.ScopeGlobal:
		scopes = []string{memory.ScopeGlobal}
	case memory.ScopeProject:
		scopes = []string{memory.ScopeProject}
	default:
		scopes = []string{memory.ScopeProject, memory.ScopeGlobal}
	}

	for _, scope := range scopes {
		st, err := e.Store(scope)
		if err != nil {
			continue
		}
		hits, err := st.Search(match, scope, 50)
		if err != nil {
			return nil, fmt.Errorf("search %s: %w", scope, err)
		}
		for _, h := range hits {
			it, err := st.Get(h.ID)
			if err != nil {
				continue
			}
			if it.Scope != scope {
				continue
			}
			if !opts.IncludeDeadEnds && (it.Status == memory.StatusDeadEnd || it.Status == memory.StatusCorrected) {
				continue
			}
			cands = append(cands, candidate{item: it, lex: h.Rank})
		}
	}

	// Fallback: FTS5 needs whole token matches, so a natural language query
	// often shares no token with the stored text. Substring match recovers
	// those cases without giving up the ranking FTS5 provides.
	if len(cands) == 0 {
		terms := store.NormalizeQuery(opts.Query)
		for _, scope := range scopes {
			st, err := e.Store(scope)
			if err != nil {
				continue
			}
			hits, err := st.SearchLike(terms, scope, 50)
			if err != nil {
				continue
			}
			for _, h := range hits {
				it, err := st.Get(h.ID)
				if err != nil {
					continue
				}
				if it.Scope != scope {
					continue
				}
				if !opts.IncludeDeadEnds && (it.Status == memory.StatusDeadEnd || it.Status == memory.StatusCorrected) {
					continue
				}
				cands = append(cands, candidate{item: it, lex: h.Rank})
			}
		}
	}

	if len(cands) == 0 {
		return nil, nil
	}

	// bm25 is negative, more negative means more relevant. Normalize to [0,1].
	minRank, maxRank := cands[0].lex, cands[0].lex
	for _, c := range cands {
		if c.lex < minRank {
			minRank = c.lex
		}
		if c.lex > maxRank {
			maxRank = c.lex
		}
	}
	rankRange := maxRank - minRank

	now := e.now()

	// Rank on the live score: outcome evidence plus usage reinforcement.
	// Reading the stored score alone would ignore how often an item was
	// actually useful.
	for i := range cands {
		st, err := e.Store(cands[i].item.Scope)
		if err != nil {
			cands[i].item.Score = 0
			continue
		}
		sigs, err := st.Signals(cands[i].item.ID)
		if err != nil {
			sigs = nil
		}
		cands[i].item.Score = score.TotalScore(sigs, cands[i].item.UseCount, cands[i].item.LastUsed, now)
	}

	maxUse, minUse := cands[0].item.Score, cands[0].item.Score
	for _, c := range cands {
		if c.item.Score > maxUse {
			maxUse = c.item.Score
		}
		if c.item.Score < minUse {
			minUse = c.item.Score
		}
	}
	useRange := maxUse - minUse

	// A project item outranks a global item with the same relevance: the
	// project scope is more specific, so it wins ties and near-ties.
	const scopeBoost = 0.05

	ranked := make([]candidate, 0, len(cands))
	for _, c := range cands {
		lex := 0.0
		if rankRange > 0 {
			lex = (maxRank - c.lex) / rankRange
		} else {
			lex = 1
		}
		use := 0.0
		if useRange > 0 {
			use = (c.item.Score - minUse) / useRange
		} else if c.item.Score > 0 {
			use = 1
		}
		rec := score.Recency(c.item.UpdatedAt, now)
		final := 1.0*lex + 0.6*use + 0.2*rec
		if c.item.Scope == memory.ScopeProject {
			final += scopeBoost
		}
		c.item.Score = final
		ranked = append(ranked, c)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].item.Score != ranked[j].item.Score {
			return ranked[i].item.Score > ranked[j].item.Score
		}
		return ranked[i].item.ID < ranked[j].item.ID
	})

	kindSet := map[string]bool{}
	for _, k := range opts.Kinds {
		kindSet[k] = true
	}

	results := []RecallResult{}
	used := 0
	// A single large item must not spend the whole budget: the agent would
	// get one item and never see the other candidates. Every item gets at
	// most a quarter of the budget for its body, so several items fit and
	// the full text stays reachable through `aimem show`.
	perItemBody := opts.TokenBudget / 4
	if perItemBody < 16 {
		perItemBody = 16
	}
	for _, c := range ranked {
		if len(results) >= opts.Limit {
			break
		}
		if len(kindSet) > 0 && !kindSet[string(c.item.Kind)] {
			continue
		}
		body := c.item.Body
		truncated := false
		if !opts.Full {
			titleCost := EstimateTokens(c.item.Title)
			if EstimateTokens(body) > perItemBody {
				body = truncateToTokens(body, perItemBody)
				truncated = true
			}
			cost := titleCost + EstimateTokens(body)
			if used+cost > opts.TokenBudget {
				if len(results) > 0 {
					break
				}
				// Nothing returned yet, so this item still gets whatever is
				// left of the budget instead of being dropped.
				remaining := opts.TokenBudget - used - titleCost
				if remaining <= 0 {
					body = ""
				} else {
					body = truncateToTokens(body, remaining)
				}
				truncated = true
				cost = titleCost + EstimateTokens(body)
			}
		}
		used += EstimateTokens(c.item.Title) + EstimateTokens(body)
		results = append(results, RecallResult{
			ID:          c.item.ID,
			Kind:        string(c.item.Kind),
			Title:       c.item.Title,
			Body:        body,
			Tags:        c.item.Tags,
			Status:      string(c.item.Status),
			Score:       round3(c.item.Score),
			Scope:       c.item.Scope,
			Truncated:   truncated,
			Fundamental: c.item.Fundamental,
		})
	}

	// Record usage so unused items decay over time, and refresh the stored
	// score so the next recall ranks this item slightly higher.
	for _, r := range results {
		st, err := e.Store(r.Scope)
		if err != nil {
			continue
		}
		if err := st.Touch(r.ID, now); err != nil {
			continue
		}
		it, err := st.Get(r.ID)
		if err != nil {
			continue
		}
		sigs, err := st.Signals(r.ID)
		if err != nil {
			sigs = nil
		}
		it.Score = score.TotalScore(sigs, it.UseCount, it.LastUsed, now)
		_ = st.Update(it)
	}
	return results, nil
}

// EstimateTokens approximates token count without a tokenizer.
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	return len(s)/4 + 4
}

// truncateToTokens cuts text down to roughly the given token count, keeping
// whole words so the result stays readable.
func truncateToTokens(s string, tokens int) string {
	if tokens <= 0 || s == "" {
		return ""
	}
	limit := (tokens - 4) * 4
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	cut := s[:limit]
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}
	return cut
}

// Promotion is a project item that proved useful often enough to be worth
// keeping in the global scope.
type Promotion struct {
	Item      memory.Item
	Reason    string
	UseCount  int
	SignalCnt int
}

// PromotionThreshold is the number of distinct confirmations a project item
// needs before it is proposed for the global scope.
const PromotionThreshold = 2

// FindPromotions returns project items that are worth copying to the global
// scope. It reports candidates only; the caller decides whether to promote.
//
// A project item qualifies when it was confirmed as useful from at least two
// distinct sources and it has been recalled more than once. Both conditions
// together mean the item generalises beyond a single conversation.
func (e *Engine) FindPromotions() ([]Promotion, error) {
	project := e.optionalProject()
	if project == nil || e.Global == nil {
		return nil, nil
	}
	items, err := project.List(memory.ScopeProject)
	if err != nil {
		return nil, err
	}
	globalItems, err := e.Global.List(memory.ScopeGlobal)
	if err != nil {
		return nil, err
	}
	globalTitles := make(map[string]bool, len(globalItems))
	for _, it := range globalItems {
		globalTitles[it.Title] = true
	}

	signals, err := project.AllSignals()
	if err != nil {
		return nil, err
	}
	byItem := map[string][]memory.Signal{}
	for _, s := range signals {
		byItem[s.ItemID] = append(byItem[s.ItemID], s)
	}

	var out []Promotion
	for _, it := range items {
		if globalTitles[it.Title] {
			continue
		}
		sigs := byItem[it.ID]
		sources := map[string]bool{}
		useful := 0
		for _, s := range sigs {
			if s.Outcome == memory.OutcomeUseful {
				useful++
				sources[s.Source] = true
			}
		}
		if len(sources) < PromotionThreshold || it.UseCount < 2 {
			continue
		}
		out = append(out, Promotion{
			Item:      it,
			Reason:    fmt.Sprintf("confirmed by %d sources and recalled %d times", len(sources), it.UseCount),
			UseCount:  it.UseCount,
			SignalCnt: useful,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UseCount != out[j].UseCount {
			return out[i].UseCount > out[j].UseCount
		}
		return out[i].Item.ID < out[j].Item.ID
	})
	return out, nil
}

// Promote copies a project item into the global scope and removes it from the
// project scope. The global copy keeps the signal history, so the score and
// status carry over.
func (e *Engine) Promote(id string) (memory.Item, error) {
	project := e.optionalProject()
	if project == nil || e.Global == nil {
		return memory.Item{}, errors.New("promotion needs both scopes")
	}
	it, err := project.Get(id)
	if err != nil {
		return memory.Item{}, err
	}
	if it.Scope != memory.ScopeProject {
		return memory.Item{}, fmt.Errorf("item %s is not in the project scope", id)
	}

	sigs, err := project.Signals(id)
	if err != nil {
		return memory.Item{}, err
	}
	now := e.now()
	global := it
	global.Scope = memory.ScopeGlobal
	global.ID = idgen.New()
	global.CreatedAt = now
	global.UpdatedAt = now
	global.Score = score.TotalScore(sigs, it.UseCount, it.LastUsed, now)
	if err := e.Global.Insert(global); err != nil {
		return memory.Item{}, err
	}
	for _, s := range sigs {
		s.ItemID = global.ID
		s.ID = 0
		if err := e.Global.AddSignal(s); err != nil {
			return memory.Item{}, err
		}
	}
	if err := project.Delete(id); err != nil {
		return memory.Item{}, err
	}
	return global, nil
}

func round3(v float64) float64 {
	return float64(int64(v*1000+0.5)) / 1000
}
