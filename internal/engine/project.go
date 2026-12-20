package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// projectRecord is one registered project.
//
// The paths are kept in full because the registry is a local file: it has to
// answer whether an old checkout is still on disk, and that needs the real
// path. The remote is kept as a hash, because a remote URL can carry a
// credential in its userinfo part.
type projectRecord struct {
	ID     string   `json:"id"`
	Remote string   `json:"remote,omitempty"`
	Paths  []string `json:"paths,omitempty"`
}

// projectRegistry maps a project to the store it owns.
type projectRegistry struct {
	Projects map[string]projectRecord `json:"projects"`
}

func loadRegistry(path string) (*projectRegistry, error) {
	reg := &projectRegistry{Projects: map[string]projectRecord{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return reg, nil
		}
		return nil, fmt.Errorf("read project registry %s: %w", path, err)
	}
	if err := json.Unmarshal(data, reg); err != nil {
		return nil, fmt.Errorf("parse project registry %s: %w", path, err)
	}
	if reg.Projects == nil {
		reg.Projects = map[string]projectRecord{}
	}
	return reg, nil
}

// saveRegistry writes the registry through a temporary file.
//
// The rename is atomic, so a second process reading the registry at the same
// time sees either the old file or the new one, never a half written one.
func saveRegistry(path string, reg *projectRegistry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// ProjectID returns the identifier of a project root.
//
// It is a hash of the absolute path. The hash keeps the store directory
// short, and keeps the layout of the machine out of the file name.
//
// The identifier alone does not survive a move: the same project at another
// path hashes to another identifier. That is why the registry exists.
func ProjectID(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return hex.EncodeToString(sum[:])[:16]
}

// projectRemoteKey returns the key of the git remote of a project root.
//
// The remote identifies the repository, not the checkout, so it stays the
// same when the project is moved to another path or cloned on another
// machine. The key is a hash, so a remote URL with a credential in it never
// reaches the registry in clear.
func projectRemoteKey(root string) string {
	url := gitOriginURL(root)
	if url == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalizeRemote(url)))
	return hex.EncodeToString(sum[:])[:16]
}

// gitOriginURL returns the URL of the origin remote of a checkout.
//
// It reads the git config directly, so it works without the git binary and
// without a repository that was ever fetched.
func gitOriginURL(root string) string {
	gitDir := filepath.Join(root, ".git")
	info, err := os.Stat(gitDir)
	if err != nil {
		return ""
	}
	if !info.IsDir() {
		// A worktree or a submodule keeps a pointer file instead of a
		// directory.
		data, err := os.ReadFile(gitDir)
		if err != nil {
			return ""
		}
		line := strings.TrimSpace(string(data))
		if !strings.HasPrefix(line, "gitdir:") {
			return ""
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(target) {
			target = filepath.Join(root, target)
		}
		gitDir = target
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "config"))
	if err != nil {
		return ""
	}
	return parseOriginURL(string(data))
}

// parseOriginURL reads the url of the origin remote out of a git config.
func parseOriginURL(config string) string {
	inOrigin := false
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inOrigin = strings.EqualFold(line, `[remote "origin"]`)
			continue
		}
		if !inOrigin {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), "url") {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// normalizeRemote brings the different spellings of a remote to one form, so
// the same repository hashes the same whether it was cloned over https or
// over ssh.
func normalizeRemote(url string) string {
	url = strings.TrimSpace(url)
	url = strings.TrimSuffix(url, "/")
	url = strings.TrimSuffix(url, ".git")
	if i := strings.Index(url, "://"); i >= 0 {
		url = url[i+3:]
	}
	if i := strings.LastIndex(url, "@"); i >= 0 {
		url = url[i+1:]
	}
	if i := strings.Index(url, ":"); i >= 0 {
		// The scp form git@host:owner/repo.
		url = url[:i] + "/" + url[i+1:]
	}
	return strings.ToLower(url)
}

// resolveProjectID returns the store identifier of a project root.
//
// The registry is what makes the identifier survive a move. A project that
// is moved keeps its remote, so the remote key finds the identifier it was
// registered under, and the memory stays reachable.
//
// A project without a remote falls back to its path. When its old checkout
// is gone and another checkout with the same directory name appears, that is
// read as a move: the old identifier is reused.
func resolveProjectID(globalHome, root string) (string, error) {
	registryPath := filepath.Join(globalHome, ProjectStoreDirName, registryName)
	reg, err := loadRegistry(registryPath)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	pathKey := ProjectID(abs)
	remoteKey := projectRemoteKey(abs)

	if remoteKey != "" {
		for _, rec := range reg.Projects {
			if rec.Remote != "" && rec.Remote == remoteKey {
				return recordPath(reg, registryPath, rec, abs, pathKey, remoteKey)
			}
		}
	}
	if rec, ok := reg.Projects[pathKey]; ok {
		return recordPath(reg, registryPath, rec, abs, pathKey, remoteKey)
	}
	if moved, ok := findMovedProject(reg, abs); ok {
		return recordPath(reg, registryPath, moved, abs, pathKey, remoteKey)
	}
	rec := projectRecord{ID: pathKey, Remote: remoteKey, Paths: []string{abs}}
	reg.Projects[pathKey] = rec
	if err := saveRegistry(registryPath, reg); err != nil {
		return "", err
	}
	return pathKey, nil
}

// recordPath writes a lookup of this path into the record and returns the
// identifier.
func recordPath(reg *projectRegistry, registryPath string, rec projectRecord, abs, pathKey, remoteKey string) (string, error) {
	updated := false
	if remoteKey != "" && rec.Remote != remoteKey {
		rec.Remote = remoteKey
		updated = true
	}
	for _, p := range rec.Paths {
		if p == abs {
			return rec.ID, nil
		}
	}
	rec.Paths = append(rec.Paths, abs)
	updated = true
	if !updated {
		return rec.ID, nil
	}
	reg.Projects[rec.ID] = rec
	if err := saveRegistry(registryPath, reg); err != nil {
		return "", err
	}
	return rec.ID, nil
}

// findMovedProject looks for a project that was registered under a path that
// is gone and that has the same directory name as this one.
//
// That is the signature of a move, and it only applies to a project without
// a remote: a remote already identifies the repository on its own.
func findMovedProject(reg *projectRegistry, abs string) (projectRecord, bool) {
	name := filepath.Base(abs)
	for _, rec := range reg.Projects {
		if rec.Remote != "" {
			continue
		}
		for _, p := range rec.Paths {
			if filepath.Base(p) != name {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				continue
			}
			return rec, true
		}
	}
	return projectRecord{}, false
}

// registryName is the file that holds the project registry.
const registryName = "projects.json"

// ProjectScopeDir returns the directory that holds the project store of a
// project root, and moves a store that still lives inside the project folder
// to it.
//
// The identifier comes from the registry, so the store follows the project
// when it is moved to another path.
func ProjectScopeDir(globalHome, root string) (string, error) {
	id, err := resolveProjectID(globalHome, root)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(globalHome, ProjectStoreDirName, id)
	if err := migrateProjectStore(root, dir, DataDirName); err != nil {
		return "", err
	}
	return dir, nil
}
