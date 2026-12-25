package scan

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func names(entries []SizedNode) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Node.Name)
	}
	return out
}

func TestLargest(t *testing.T) {
	root := t.TempDir()
	write(t, root+"/a/b/c/d/big", 900_000)
	write(t, root+"/a/medium", 500_000)
	write(t, root+"/small", 50_000)
	write(t, root+"/a/b/tiny", 5_000)
	write(t, root+"/empty", 0)
	if err := os.Link(root+"/a/medium", root+"/a/linked"); err != nil {
		t.Fatal(err)
	}
	tree := mustScan(t, root)
	owner := "medium"
	for _, in := range tree.links.inodes {
		owner = in.owner.Name // the only one with the size
	}

	ctx := context.Background()
	if got, want := names(Largest(ctx, tree.Root, 10)), []string{"big", owner, "small", "tiny"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := names(Largest(ctx, tree.Root, 2)), []string{"big", owner}; !slices.Equal(got, want) {
		t.Errorf("limited: got %q, want %q", got, want)
	}
	b := tree.Root
	for _, name := range []string{"a", "b"} {
		b = b.Sorted()[slicesIndex(b, name)]
	}
	if got, want := names(Largest(ctx, b, 10)), []string{"big", "tiny"}; !slices.Equal(got, want) {
		t.Errorf("below a/b: got %q, want %q", got, want)
	}
	if got := Largest(ctx, tree.Root, 0); len(got) != 0 {
		t.Errorf("no limit: got %q", names(got))
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if got := Largest(cancelled, tree.Root, 10); len(got) != 0 {
		t.Errorf("cancelled: got %q", names(got))
	}
}

// The heap must agree with sorting everything.
func TestLargestMany(t *testing.T) {
	root := &Node{Name: "/", IsDir: true}
	var all []SizedNode
	for d := range 20 {
		dir := &Node{Name: fmt.Sprint("d", d), Parent: root, IsDir: true}
		var files []*Node
		for f := range 50 {
			n := &Node{Name: fmt.Sprintf("%d-%d", d, f), Parent: dir}
			n.size.Store(int64((d*50+f)*7919%1009 + 1))
			files = append(files, n)
			all = append(all, SizedNode{n, n.Size()})
		}
		dir.setChildren(files)
		root.setChildren(append(slices.Clone(root.Children()), dir))
	}
	slices.SortFunc(all, func(a, b SizedNode) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), cmp.Compare(a.Node.Name, b.Node.Name))
	})
	for _, limit := range []int{1, 2, 7, 100, 999, 1000, 2000} {
		if got, want := Largest(context.Background(), root, limit), all[:min(limit, len(all))]; !slices.Equal(got, want) {
			t.Errorf("limit %d differs from a full sort", limit)
		}
	}
}

func TestSearch(t *testing.T) {
	root := t.TempDir()
	write(t, root+"/Proyecto/informe FINAL.pdf", 90_000)
	write(t, root+"/Proyecto/otro", 5_000)
	write(t, root+"/x/finales/nota", 20_000)
	write(t, root+"/Mu\u0301sica/a", 9_000) // ú as two characters, as some apps write it
	tree := mustScan(t, root)
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"final", []string{"informe FINAL.pdf", "finales"}},
		{"FINAL", []string{"informe FINAL.pdf", "finales"}},
		{"m\u00fasica", []string{"Mu\u0301sica"}},
		{"M\u00daSICA", []string{"Mu\u0301sica"}},
		{"nothing", []string{}},
		{filepath.Base(root), []string{}}, // the folder itself isn't below itself
	} {
		if got := names(Search(context.Background(), tree.Root, tc.text, 10)); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
}
