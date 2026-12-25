package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tavodev/diskpy/internal/scan"
)

// tempRoot returns an empty folder by its real path, as startScan uses it.
func tempRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func write(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustScan(t *testing.T, root string) *scan.Tree {
	t.Helper()
	tree, err := scan.Scan(context.Background(), root, &scan.Progress{})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// useTempCache keeps the test away from the user's own cache.
func useTempCache(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
}

func mustCachePath(t *testing.T, root string) string {
	t.Helper()
	path, err := cachePath(root)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCacheRoundTrip(t *testing.T) {
	useTempCache(t)
	root := tempRoot(t)
	write(t, filepath.Join(root, "a", "x"), 50_000)
	write(t, filepath.Join(root, "y"), 9_000)

	if hasCache(root) {
		t.Error("hasCache before saving")
	}
	if _, _, err := loadCache(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("loadCache before saving: %v", err)
	}

	saveCache(mustScan(t, root), 1)
	write(t, filepath.Join(root, "z"), 70_000)
	want := mustScan(t, root)
	saveCache(want, 2) // replaces the first one

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if !hasCache(root) || !hasCache(link) {
		t.Error("hasCache is false after saving")
	}
	got, stamp, err := loadCache(root)
	if err != nil {
		t.Fatal(err)
	}
	if stamp != 2 {
		t.Errorf("stamp = %d, want 2", stamp)
	}
	if got.Root.Name != root || got.Root.Size() != want.Root.Size() || got.Root.Files() != 3 {
		t.Errorf("got %s, %d bytes, %d files; want %s, %d bytes, 3 files",
			got.Root.Name, got.Root.Size(), got.Root.Files(), root, want.Root.Size())
	}

	dir := filepath.Dir(mustCachePath(t, root))
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 { // it holds the names of the user's files
		t.Errorf("cache folder mode = %o, want 700", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("%d files in the cache folder, want only the tree", len(entries))
	}
}

func TestLoadCacheRejects(t *testing.T) {
	useTempCache(t)
	root := tempRoot(t)
	write(t, filepath.Join(root, "a", "x"), 50_000)
	saveCache(mustScan(t, root), 1)
	path := mustCachePath(t, root)
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	otherRoot := tempRoot(t)
	saveCache(mustScan(t, otherRoot), 1)
	other, err := os.ReadFile(mustCachePath(t, otherRoot))
	if err != nil {
		t.Fatal(err)
	}

	older := bytes.Clone(valid)
	older[len("DSKP")]-- // the format version

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"garbage", []byte("this is not a saved tree at all")},
		{"truncated", valid[:len(valid)-1]},
		{"older format", older},
		{"different root", other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := loadCache(root); err == nil {
				t.Error("loadCache accepted it")
			}
		})
	}

	// None of that gets in the way of saving again.
	saveCache(mustScan(t, root), 3)
	if _, stamp, err := loadCache(root); err != nil || stamp != 3 {
		t.Errorf("after saving again: stamp %d, %v", stamp, err)
	}
}
