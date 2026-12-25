package scan

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dump renders a tree canonically: one line per node, children by name.
func dump(n *Node) string {
	var sb strings.Builder
	var walk func(n *Node, path string)
	walk = func(n *Node, path string) {
		fmt.Fprintf(&sb, "%s dir=%v size=%d files=%d\n", path, n.IsDir, n.Size(), n.Files())
		children := slices.Clone(n.Children())
		slices.SortFunc(children, func(a, b *Node) int { return strings.Compare(a.Name, b.Name) })
		for _, c := range children {
			walk(c, path+"/"+c.Name)
		}
	}
	walk(n, ".")
	return sb.String()
}

func mustScan(t *testing.T, root string) *Tree {
	t.Helper()
	n, err := Scan(context.Background(), root, &Progress{})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func fixture(t *testing.T) string {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "a", "x"), 5000)
	write(t, filepath.Join(root, "a", "deep", "y"), 70000)
	write(t, filepath.Join(root, "b", "z"), 9000)
	write(t, filepath.Join(root, "b", "sub", "w"), 9000)
	write(t, filepath.Join(root, "c", "keep"), 100)
	write(t, filepath.Join(root, "top"), 300)
	return root
}

func mutate(t *testing.T, root string) {
	write(t, filepath.Join(root, "a", "x"), 90000)           // grown
	write(t, filepath.Join(root, "a", "new"), 20000)         // added
	os.RemoveAll(filepath.Join(root, "b"))                   // removed subtree
	write(t, filepath.Join(root, "c", "n", "m", "f"), 40000) // new subtree
	os.Remove(filepath.Join(root, "top"))
}

func TestRescan(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changes func(root string) []Change
	}{
		{"per-directory", func(root string) []Change {
			return []Change{{Path: root}, {Path: root + "/a"}, {Path: root + "/b"}, {Path: root + "/b/sub"},
				{Path: root + "/c"}, {Path: root + "/c/n"}, {Path: root + "/c/n/m"}}
		}},
		{"recursive root", func(root string) []Change {
			return []Change{{Path: root, Recursive: true}, {Path: root + "/a"}}
		}},
		{"recursive subtree", func(root string) []Change {
			return []Change{{Path: root}, {Path: root + "/a", Recursive: true}, {Path: root + "/c/"}, {Path: root + "/c/n/m"}}
		}},
		{"missing parent in same level", func(root string) []Change {
			// c/n is new and unreported, so c/n/m resolves to c, which must
			// be rescanned whole even though a/deep is relisted alongside it.
			return []Change{{Path: root}, {Path: root + "/a"}, {Path: root + "/a/deep/q"}, {Path: root + "/c/n/m"}, {Path: root + "/b/sub/q"}}
		}},
		{"only deepest reported", func(root string) []Change {
			return []Change{{Path: root}, {Path: root + "/a"}, {Path: root + "/c/n/m"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			tree := mustScan(t, root)
			mutate(t, root)
			changes := append(tc.changes(root), Change{Path: "/elsewhere"})
			if err := Rescan(context.Background(), tree, changes, &Progress{}); err != nil {
				t.Fatal(err)
			}
			if got, want := dump(tree.Root), dump(mustScan(t, root).Root); got != want {
				t.Errorf("rescanned tree differs from a fresh scan\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestDirectoryLookupAfterRelist(t *testing.T) {
	root := t.TempDir()
	for i := range 64 {
		write(t, filepath.Join(root, fmt.Sprint("d", i), "file"), 1)
	}
	tree := mustScan(t, root)
	lookups := make(directoryLookups)
	for i := range 5 {
		path := filepath.Join(root, fmt.Sprint("d", i))
		if n, exact := lookups.find(tree.Root, path); !exact || n.Path() != path {
			t.Fatalf("lookup %q returned %q (exact = %v)", path, n.Path(), exact)
		}
	}

	oldPath := filepath.Join(root, "d0")
	newPath := filepath.Join(root, "renamed")
	if err := os.Rename(oldPath, newPath); err != nil {
		t.Fatal(err)
	}
	if err := Rescan(context.Background(), tree, []Change{{Path: root}}, &Progress{}); err != nil {
		t.Fatal(err)
	}
	if n, exact := lookups.find(tree.Root, oldPath); exact || n != tree.Root {
		t.Errorf("old directory resolved to %q (exact = %v)", n.Path(), exact)
	}
	if n, exact := lookups.find(tree.Root, newPath); !exact || n.Path() != newPath {
		t.Errorf("new directory resolved to %q (exact = %v)", n.Path(), exact)
	}
}

func TestRescanFileInPlace(t *testing.T) {
	root := fixture(t)
	tree := mustScan(t, root)
	path := filepath.Join(root, "a", "x")
	parent, _ := make(directoryLookups).find(tree.Root, filepath.Dir(path))
	var file *Node
	for _, n := range parent.Children() {
		if n.Name == "x" {
			file = n
		}
	}
	if file == nil {
		t.Fatal("file missing from the scan")
	}
	write(t, path, 90000)
	event := Change{Path: path, File: true}
	for _, changed := range []bool{true, false} {
		var p Progress
		if err := Rescan(context.Background(), tree, []Change{event, event}, &p); err != nil {
			t.Fatal(err)
		}
		if p.Files.Load() != 1 || p.Changed.Load() != changed || !slices.Contains(parent.Children(), file) {
			t.Fatalf("in-place update processed %d files, changed=%v, want changed=%v",
				p.Files.Load(), p.Changed.Load(), changed)
		}
		if got, want := dump(tree.Root), dump(mustScan(t, root).Root); got != want {
			t.Fatalf("updated tree differs from a fresh scan\ngot:\n%s\nwant:\n%s", got, want)
		}
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(path, "nested"), 400)
	if err := Rescan(context.Background(), tree, []Change{event}, &Progress{}); err != nil {
		t.Fatal(err)
	}
	if got, want := dump(tree.Root), dump(mustScan(t, root).Root); got != want {
		t.Fatalf("fallback tree differs from a fresh scan\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestSaveLoad(t *testing.T) {
	tree := mustScan(t, fixture(t))
	var buf bytes.Buffer
	if err := Save(&buf, tree, 42); err != nil {
		t.Fatal(err)
	}
	loaded, stamp, err := Load(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if stamp != 42 {
		t.Errorf("stamp = %d, want 42", stamp)
	}
	if loaded.Root.Name != tree.Root.Name {
		t.Errorf("root = %q, want %q", loaded.Root.Name, tree.Root.Name)
	}
	if got, want := dump(loaded.Root), dump(tree.Root); got != want {
		t.Errorf("loaded tree differs\ngot:\n%s\nwant:\n%s", got, want)
	}
	if _, _, err := Load(bytes.NewReader(buf.Bytes()[:buf.Len()/2])); err == nil {
		t.Error("truncated file loaded without error")
	}

	tree.Root.Children()[0].Name = ""
	buf.Reset()
	if err := Save(&buf, tree, 42); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(&buf); err == nil {
		t.Error("tree with an unnamed entry loaded without error")
	}
}
