package scan

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// sameFree checks what every entry of the tree frees against measuring it on
// disk, which is a separate implementation.
func sameFree(t *testing.T, when string, tree *Tree) {
	t.Helper()
	var walk func(n *Node)
	walk = func(n *Node) {
		if t.Failed() {
			return
		}
		want, err := Measure(context.Background(), n.Path())
		if err != nil {
			t.Fatal(err)
		}
		if got := tree.Free(n); got != want.Free {
			t.Errorf("%s: %s frees %d, measured %d (size %d)", when, n.Path(), got, want.Free, n.Size())
		}
		for _, c := range n.Children() {
			walk(c)
		}
	}
	walk(tree.Root)

	// Any entries that don't contain each other, all at once.
	r := rand.New(rand.NewPCG(uint64(tree.Root.Size()), 0))
	for range 5 {
		var nodes []*Node
		var paths []string
		var pick func(n *Node)
		pick = func(n *Node) {
			for _, c := range n.Children() {
				switch {
				case r.IntN(2) == 0:
					nodes, paths = append(nodes, c), append(paths, c.Path())
				case c.IsDir:
					pick(c)
				}
			}
		}
		pick(tree.Root)
		want, err := Measure(context.Background(), paths...)
		if err != nil {
			t.Fatal(err)
		}
		if got := tree.FreeTogether(nodes...); got != want.Free {
			t.Errorf("%s: together %q free %d, measured %d", when, paths, got, want.Free)
		}
	}
}

// jungle makes random changes to a folder: files, clones, clones that changed
// later, hard links, and clones of files with several links.
type jungle struct {
	t     *testing.T
	r     *rand.Rand
	root  string
	files []string
	dirs  map[string]bool // changed since the last scan
	next  int
}

func (j *jungle) newPath() string {
	dir := j.root
	for range j.r.IntN(4) {
		dir = filepath.Join(dir, string(rune('a'+j.r.IntN(3))))
	}
	for d := dir; ; d = filepath.Dir(d) { // all may be new
		j.dirs[d] = true
		if d == j.root {
			break
		}
	}
	j.next++
	return filepath.Join(dir, fmt.Sprint("f", j.next))
}

func (j *jungle) step(overwrites bool) {
	if len(j.files) == 0 {
		j.files = append(j.files, j.newPath())
		data(j.t, j.files[0], 20_000)
		return
	}
	i := j.r.IntN(len(j.files))
	from := j.files[i]
	switch op := j.r.IntN(10); {
	case op < 3:
		to := j.newPath()
		data(j.t, to, 4096*(1+j.r.IntN(8)))
		j.files = append(j.files, to)
	case op < 6:
		to := j.newPath()
		clone(j.t, from, to)
		j.files = append(j.files, to)
	case op < 8:
		to := j.newPath()
		link(j.t, from, to)
		j.files = append(j.files, to)
	case op == 8 && overwrites:
		overwrite(j.t, from, 4096)
	default:
		if err := os.Remove(from); err != nil {
			j.t.Fatal(err)
		}
		j.dirs[filepath.Dir(from)] = true
		j.files = append(j.files[:i], j.files[i+1:]...)
	}
}

func TestFreeRandom(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			j := &jungle{t: t, r: rand.New(rand.NewPCG(seed, 1)), root: base, dirs: map[string]bool{}}
			for range 60 {
				j.step(true)
			}
			// Scanning one folder leaves some copies outside.
			for _, root := range []string{base, base + "/a", base + "/b"} {
				if _, err := os.Stat(root); err != nil {
					continue
				}
				tree := mustScan(t, root)
				sameFree(t, "scanned", tree)
				var buf bytes.Buffer
				if err := Save(&buf, tree, 1); err != nil {
					t.Fatal(err)
				}
				loaded, _, err := Load(&buf)
				if err != nil {
					t.Fatal(err)
				}
				sameFree(t, "loaded", loaded)
			}
		})
	}
}

// An update only reads the folders that changed, but copies elsewhere free
// more or less than before.
func TestFreeAfterUpdates(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			j := &jungle{t: t, r: rand.New(rand.NewPCG(seed, 2)), root: t.TempDir(), dirs: map[string]bool{}}
			for range 25 {
				j.step(false)
			}
			tree := mustScan(t, j.root)
			for round := range 8 {
				clear(j.dirs)
				for range 1 + j.r.IntN(5) {
					j.step(false)
				}
				var changes []Change
				for d := range j.dirs {
					changes = append(changes, Change{Path: d})
				}
				if err := Rescan(context.Background(), tree, changes, &Progress{}); err != nil {
					t.Fatal(err)
				}
				sameTotals(t, tree, j.root)
				sameFree(t, fmt.Sprint("update ", round), tree)
			}
		})
	}
}

// Changing a clone in place is reported as a change to a file.
func TestFreeAfterOverwrite(t *testing.T) {
	root := t.TempDir()
	data(t, root+"/a/x", 1*mib)
	clone(t, root+"/a/x", root+"/b/y")
	clone(t, root+"/a/x", root+"/c/z")
	tree := mustScan(t, root)
	sameFree(t, "before", tree)
	overwrite(t, root+"/b/y", mib/4)
	if err := Rescan(context.Background(), tree, []Change{{Path: root + "/b/y", File: true}}, &Progress{}); err != nil {
		t.Fatal(err)
	}
	sameFree(t, "after", tree)
}

func TestFreeAfterRemove(t *testing.T) {
	root := t.TempDir()
	data(t, root+"/a/x", 1*mib)
	clone(t, root+"/a/x", root+"/b/x")
	data(t, root+"/a/l", 1*mib)
	link(t, root+"/a/l", root+"/b/l")
	tree := mustScan(t, root)
	if got := tree.Free(tree.Root); got != 2*mib {
		t.Fatalf("all frees %d, want 2 MiB", got)
	}
	// In the Trash, the other copies are still there.
	if err := os.Rename(root+"/a", t.TempDir()+"/a"); err != nil {
		t.Fatal(err)
	}
	tree.Remove(tree.Root.Sorted()[slicesIndex(tree.Root, "a")])
	if got := tree.Free(tree.Root); got != 0 {
		t.Errorf("the copies left free %d, want nothing", got)
	}
	sameFree(t, "after", tree)
}

func TestFreeEntries(t *testing.T) {
	root := t.TempDir()
	data(t, root+"/copies/x", 1*mib)
	clone(t, root+"/copies/x", root+"/copies/y")
	clone(t, root+"/copies/x", root+"/copies/z")
	data(t, root+"/plain", 2*mib)
	tree := mustScan(t, root)
	if by, _ := tree.Root.SortedEntries(); by[0].Node.Name != "copies" {
		t.Error("copies is not the largest")
	}
	got, total := tree.FreeEntries(tree.Root)
	if got[0].Node.Name != "plain" || got[0].Size != 2*mib || got[1].Size != 1*mib || total != 3*mib {
		t.Errorf("got %s %d, %s %d, total %d", got[0].Node.Name, got[0].Size, got[1].Node.Name, got[1].Size, total)
	}
}
