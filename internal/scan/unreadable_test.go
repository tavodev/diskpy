package scan

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// lock makes path unreadable until the test ends.
func lock(t *testing.T, path string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o755) })
}

func TestErrorsSurviveUpdates(t *testing.T) {
	root := fixture(t)
	sub := filepath.Join(root, "b", "sub")
	deep := filepath.Join(root, "a", "deep")
	lock(t, sub)
	lock(t, deep)
	tree := mustScan(t, root)
	check := func(when string, want int64) {
		t.Helper()
		if got := tree.Errors(); got != want {
			t.Fatalf("%s: %d errors, want %d", when, got, want)
		}
	}
	rescan := func(changes ...Change) {
		t.Helper()
		if err := Rescan(context.Background(), tree, changes, &Progress{}); err != nil {
			t.Fatal(err)
		}
	}
	check("full scan", 2)

	rescan()
	check("no changes", 2)
	rescan(Change{Path: filepath.Join(root, "c")})
	check("unrelated change", 2)
	rescan(Change{Path: filepath.Join(root, "b")})
	check("parent relisted", 2)
	rescan(Change{Path: sub}, Change{Path: sub, Recursive: true})
	check("same directory failed again", 2)

	var buf bytes.Buffer
	if err := Save(&buf, tree, 1); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := Load(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dump(loaded.Root), dump(tree.Root); got != want {
		t.Fatalf("loaded tree differs\ngot:\n%s\nwant:\n%s", got, want)
	}
	tree = loaded
	check("loaded from cache", 2)

	if err := os.Chmod(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	rescan(Change{Path: sub})
	check("access granted", 1)
	if got, want := dump(tree.Root), dump(mustScan(t, root).Root); got != want {
		t.Fatalf("updated tree differs from a fresh scan\ngot:\n%s\nwant:\n%s", got, want)
	}

	moved := filepath.Join(t.TempDir(), "a")
	if err := os.Rename(filepath.Join(root, "a"), moved); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(moved, "deep"), 0o755) })
	rescan(Change{Path: root})
	check("parent removed from disk", 0)
}

func TestErrorsAfterRemove(t *testing.T) {
	root := fixture(t)
	lock(t, filepath.Join(root, "b", "sub"))
	tree := mustScan(t, root)
	b, exact := make(directoryLookups).find(tree.Root, filepath.Join(root, "b"))
	if !exact || tree.Errors() != 1 {
		t.Fatalf("found b = %v, errors = %d, want true and 1", exact, tree.Errors())
	}
	tree.Remove(b)
	if got := tree.Errors(); got != 0 {
		t.Errorf("%d errors after removing their directory, want 0", got)
	}
}

func TestChangedDirs(t *testing.T) {
	changes := []Change{
		{Path: "/r/a/1", File: true}, {Path: "/r/a/2", File: true}, {Path: "/r/a/1", File: true},
		{Path: "/r/a"},
		{Path: "/r/b"}, {Path: "/r/b", Recursive: true},
		{Path: "/r/c/3", File: true},
	}
	if got := ChangedDirs(changes); got != 3 {
		t.Errorf("ChangedDirs = %d, want 3 (/r/a, /r/b and /r/c)", got)
	}
}
