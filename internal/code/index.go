package code

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// IndexOptions controls one index run.
type IndexOptions struct {
	// Root is the repository directory to index.
	Root string
	// MaxFiles caps how many files are read. Zero means no cap.
	MaxFiles int
	// NoDoc leaves the doc comment out of the index, which keeps the
	// database small for a large repository.
	NoDoc bool
	// Now returns the timestamp stored with the index. Nil means
	// time.Now.
	Now func() time.Time
}

// IndexResult reports what one index run did.
type IndexResult struct {
	Root      string        `json:"root"`
	Files     int           `json:"files"`
	Symbols   int           `json:"symbols"`
	Edges     int           `json:"edges"`
	Packages  int           `json:"packages"`
	Changed   []string      `json:"changed"`
	Unchanged int           `json:"unchanged"`
	Duration  time.Duration `json:"-"`
}

// Index builds the index of a repository.
//
// The whole index is rebuilt on every run. A call edge can point from an
// unchanged file into a changed one, so keeping the old rows would leave the
// graph describing a code base that no longer exists. The content hash of
// every file is still recorded, so the run can report which files changed
// since the last one.
func Index(st *Store, opts IndexOptions) (IndexResult, error) {
	start := time.Now()
	if opts.Root == "" {
		return IndexResult{}, fmt.Errorf("index root is required")
	}
	abs, err := filepath.Abs(opts.Root)
	if err != nil {
		return IndexResult{}, err
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}

	previous, err := st.PreviousFiles()
	if err != nil {
		return IndexResult{}, err
	}

	files, err := goFileList(abs, opts.MaxFiles)
	if err != nil {
		return IndexResult{}, err
	}

	parser, err := NewParser(abs)
	if err != nil {
		return IndexResult{}, err
	}
	packages, err := parser.Parse()
	if err != nil {
		return IndexResult{}, err
	}
	if opts.NoDoc {
		for i := range packages {
			for j := range packages[i].Symbols {
				packages[i].Symbols[j].Doc = ""
			}
		}
	}

	result := IndexResult{Root: abs, Packages: len(packages)}

	if err := st.Wipe(); err != nil {
		return IndexResult{}, err
	}
	for _, pkg := range packages {
		if err := st.InsertSymbols(pkg.Symbols); err != nil {
			return IndexResult{}, err
		}
		result.Symbols += len(pkg.Symbols)
		if err := st.InsertEdges(pkg.Edges); err != nil {
			return IndexResult{}, err
		}
		result.Edges += len(pkg.Edges)
	}

	infos := make([]FileInfo, 0, len(files))
	for _, path := range files {
		rel, err := filepath.Rel(abs, path)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		hash, err := fileHash(path)
		if err != nil {
			continue
		}
		infos = append(infos, FileInfo{
			Path:        rel,
			ContentHash: hash,
			Size:        info.Size(),
			ModifiedAt:  info.ModTime().Unix(),
			IndexedAt:   now().Unix(),
		})
		if old, ok := previous[rel]; ok {
			if old == hash {
				result.Unchanged++
				continue
			}
		}
		result.Changed = append(result.Changed, rel)
	}
	sort.Strings(result.Changed)
	result.Files = len(infos)

	if err := st.InsertFiles(infos); err != nil {
		return IndexResult{}, err
	}
	if err := st.SetMeta("indexed_at", fmt.Sprintf("%d", now().Unix())); err != nil {
		return IndexResult{}, err
	}
	if err := st.SetMeta("root", abs); err != nil {
		return IndexResult{}, err
	}

	result.Duration = time.Since(start)
	return result, nil
}

// goFileList lists the Go files of a repository, skipping the directories
// that hold no source worth indexing.
func goFileList(root string, maxFiles int) ([]string, error) {
	var files []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skipDir(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if maxFiles > 0 && len(files) >= maxFiles {
			return filepath.SkipAll
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// fileHash returns the content hash of one file.
//
// The hash decides whether a file changed, so it has to cover the whole
// content. A modification time alone would miss a file that changed and was
// checked out again with the same timestamp.
func fileHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
