package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// writeGitConfig writes a git config that points at a remote, so the project
// can be identified by its repository instead of by its path.
func writeGitConfig(t *testing.T, root, remote string) {
	t.Helper()
	gitDir := filepath.Join(root, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = " + remote + "\n"
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A project that is moved to another path keeps the same store, because the
// remote identifies the repository, not the checkout.
func TestProjectStoreFollowsAMovedCheckout(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	first := filepath.Join(dir, "old", "proj")
	second := filepath.Join(dir, "new", "proj")
	for _, d := range []string{home, first, second} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeGitConfig(t, first, "https://github.com/lendradev/aimem.git")
	writeGitConfig(t, second, "https://github.com/lendradev/aimem.git")
	t.Setenv("AI_MEMORY_HOME", filepath.Join(home, ".aimem"))
	t.Setenv("AI_MEMORY_PROJECT", "")

	_, p1, err := DefaultPaths(first)
	if err != nil {
		t.Fatal(err)
	}
	_, p2, err := DefaultPaths(second)
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Fatalf("a moved project points at another store: %q and %q", p1, p2)
	}
}

// The same repository over ssh and over https is one project.
func TestRemoteSpellingsAreOneProject(t *testing.T) {
	dir := t.TempDir()
	https := filepath.Join(dir, "a", "proj")
	ssh := filepath.Join(dir, "b", "proj")
	for _, d := range []string{https, ssh} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeGitConfig(t, https, "https://github.com/lendradev/aimem.git")
	writeGitConfig(t, ssh, "git@github.com:lendradev/aimem.git")
	if normalizeRemote("https://github.com/lendradev/aimem.git") != normalizeRemote("git@github.com:lendradev/aimem.git") {
		t.Fatalf("the two spellings do not normalize to one key")
	}
	if projectRemoteKey(https) != projectRemoteKey(ssh) {
		t.Fatal("the two spellings hash to different keys")
	}
}

// A project without a remote still keeps its store when it is moved, as long
// as the old checkout is gone and the directory name is the same.
func TestMovedProjectWithoutRemoteKeepsItsStore(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	first := filepath.Join(dir, "old", "myproj")
	second := filepath.Join(dir, "new", "myproj")
	for _, d := range []string{home, first, second} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AI_MEMORY_HOME", filepath.Join(home, ".aimem"))
	t.Setenv("AI_MEMORY_PROJECT", "")

	_, p1, err := DefaultPaths(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(first); err != nil {
		t.Fatal(err)
	}
	_, p2, err := DefaultPaths(second)
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Fatalf("a moved project without a remote points at another store: %q and %q", p1, p2)
	}
}

// Two projects that are alive at the same time never share a store.
func TestTwoLiveProjectsKeepSeparateStores(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	a := filepath.Join(dir, "a", "proj")
	b := filepath.Join(dir, "b", "proj")
	for _, d := range []string{home, a, b} {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AI_MEMORY_HOME", filepath.Join(home, ".aimem"))
	t.Setenv("AI_MEMORY_PROJECT", "")

	_, pa, err := DefaultPaths(a)
	if err != nil {
		t.Fatal(err)
	}
	_, pb, err := DefaultPaths(b)
	if err != nil {
		t.Fatal(err)
	}
	if pa == pb {
		t.Fatalf("two projects share the store %q", pa)
	}
}

// The registry holds the paths a project was seen at, and the remote as a
// hash. A remote URL with a credential in it must not reach the file.
func TestRegistryKeepsNoCredential(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	proj := filepath.Join(dir, "proj")
	for _, d := range []string{home, proj} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeGitConfig(t, proj, "https://token:s3cret@github.com/lendradev/aimem.git")
	t.Setenv("AI_MEMORY_HOME", filepath.Join(home, ".aimem"))
	t.Setenv("AI_MEMORY_PROJECT", "")

	if _, _, err := DefaultPaths(proj); err != nil {
		t.Fatal(err)
	}
	registryPath := filepath.Join(home, ".aimem", ProjectStoreDirName, registryName)
	data, err := os.ReadFile(registryPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "" {
		t.Fatal("the registry is empty")
	}
	for _, secret := range []string{"s3cret", "token"} {
		if contains(string(data), secret) {
			t.Fatalf("the registry holds %q:\n%s", secret, data)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
