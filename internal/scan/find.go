package scan

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Largest returns up to limit files below dir, at any depth, largest first.
// Data with several hard links shows up once, at the path that carries its
// size. It returns early, with what it has, if ctx is cancelled.
func Largest(ctx context.Context, dir *Node, limit int) []SizedNode {
	return find(ctx, dir, limit, func(n *Node) bool { return !n.IsDir && n.Size() > 0 })
}

// Search returns up to limit files and directories below dir whose name
// contains text, largest first, ignoring case.
func Search(ctx context.Context, dir *Node, text string, limit int) []SizedNode {
	text = foldName(text)
	return find(ctx, dir, limit, func(n *Node) bool { return strings.Contains(foldName(n.Name), text) })
}

// foldName makes names comparable: the same accented letter can be stored as one
// character or as two.
func foldName(s string) string {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			s = norm.NFC.String(s)
			break
		}
	}
	return strings.ToLower(s)
}

// find keeps the limit largest matches in a min-heap, as trees can hold
// millions of nodes.
func find(ctx context.Context, dir *Node, limit int, match func(*Node) bool) []SizedNode {
	if limit <= 0 {
		return nil
	}
	var top []SizedNode // top[0] is the smallest one kept
	var walk func(dir *Node)
	walk = func(dir *Node) {
		if ctx.Err() != nil {
			return
		}
		for _, n := range dir.Children() {
			// A size can change while an update runs, so it's read only once.
			if size := n.Size(); (len(top) < limit || size > top[0].Size) && match(n) {
				if len(top) < limit {
					top = append(top, SizedNode{n, size})
					siftUp(top)
				} else {
					top[0] = SizedNode{n, size}
					siftDown(top)
				}
			}
			if n.IsDir {
				walk(n)
			}
		}
	}
	walk(dir)
	slices.SortStableFunc(top, func(a, b SizedNode) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), strings.Compare(a.Node.Name, b.Node.Name))
	})
	return top
}

func siftUp(h []SizedNode) {
	for i := len(h) - 1; i > 0; {
		parent := (i - 1) / 2
		if h[parent].Size <= h[i].Size {
			return
		}
		h[parent], h[i] = h[i], h[parent]
		i = parent
	}
}

func siftDown(h []SizedNode) {
	for i := 0; ; {
		least := i
		for c := 2*i + 1; c <= 2*i+2 && c < len(h); c++ {
			if h[c].Size < h[least].Size {
				least = c
			}
		}
		if least == i {
			return
		}
		h[least], h[i] = h[i], h[least]
		i = least
	}
}
