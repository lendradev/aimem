package code

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lendradev/aimem/internal/store"
)

// indexNow and indexTime are the clock the index age is measured against.
// They are variables so a test can freeze them.
var (
	indexNow  = time.Now
	indexTime = func(seconds int64) time.Time { return time.Unix(seconds, 0) }
)

// DefaultExploreLimit is how many symbols one explore call returns.
const DefaultExploreLimit = 20

// ExploreResult is the answer to one code question.
//
// It holds the source of the matching symbols, the callers of the top match
// so the agent can see who depends on it, and the radius of the change so the
// agent knows what to check.
type ExploreResult struct {
	Query   string         `json:"query"`
	Symbols []Symbol       `json:"symbols"`
	Callers []Hit          `json:"callers"`
	Impact  map[string]int `json:"impact"`
	// IndexAge is how long ago the index was built. A stale index answers
	// questions about code that has already changed, so the age is reported
	// next to the answer.
	IndexAge string `json:"index_age"`
}

// Explore answers a question about the indexed code.
//
// The lookup goes through the full text index, so a query matches on the
// symbol name, its qualified name, its signature, and its doc comment. An
// exact name match is put in front, because that is what an agent usually
// meant.
func Explore(st *Store, query string, limit int) (ExploreResult, error) {
	if limit <= 0 {
		limit = DefaultExploreLimit
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return ExploreResult{}, fmt.Errorf("query is required")
	}
	res := ExploreResult{Query: query}

	match := store.FTS5Match(query)
	if match != "" {
		symbols, err := st.Search(match, limit)
		if err != nil {
			return ExploreResult{}, err
		}
		res.Symbols = rankSymbols(symbols, query)
	}
	if len(res.Symbols) > limit {
		res.Symbols = res.Symbols[:limit]
	}

	if len(res.Symbols) > 0 {
		top := res.Symbols[0]
		callers, err := st.Callers(top.ID)
		if err != nil {
			return ExploreResult{}, err
		}
		SortHits(callers)
		res.Callers = callers

		impact, err := st.Impact(top.ID, 2)
		if err != nil {
			return ExploreResult{}, err
		}
		res.Impact = impact
	}

	res.IndexAge = indexAge(st)
	return res, nil
}

// rankSymbols puts the best match for a query in front.
//
// The full text index ranks by relevance, which mixes a name match with a
// doc match. A caller that typed a symbol name wants that symbol, so an
// exact match wins over everything else.
func rankSymbols(symbols []Symbol, query string) []Symbol {
	exact, prefix, rest := []Symbol{}, []Symbol{}, []Symbol{}
	for _, sym := range symbols {
		switch {
		case sym.Name == query || sym.Qualified == query:
			exact = append(exact, sym)
		case strings.HasPrefix(sym.Name, query):
			prefix = append(prefix, sym)
		default:
			rest = append(rest, sym)
		}
	}
	out := make([]Symbol, 0, len(symbols))
	out = append(out, exact...)
	out = append(out, prefix...)
	out = append(out, rest...)
	return out
}

// indexAge reports how long ago the index was built.
func indexAge(st *Store) string {
	value, err := st.Meta("indexed_at")
	if err != nil || value == "" {
		return "unknown"
	}
	var seconds int64
	if _, err := fmt.Sscanf(value, "%d", &seconds); err != nil {
		return "unknown"
	}
	age := indexNow().Sub(indexTime(seconds))
	switch {
	case age < time.Minute:
		return "just now"
	case age < time.Hour:
		return fmt.Sprintf("%d minutes", int(age.Minutes()))
	case age < 24*time.Hour:
		return fmt.Sprintf("%d hours", int(age.Hours()))
	default:
		return fmt.Sprintf("%d days", int(age.Hours()/24))
	}
}

// sortedImpact turns the impact map into a stable list.
func sortedImpact(impact map[string]int) []string {
	out := make([]string, 0, len(impact))
	for id := range impact {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
