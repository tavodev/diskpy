package scan

import (
	"iter"
	"slices"
	"strings"
)

// FolderSizes returns the size of every folder directly inside dir by name, or
// nil if dir isn't in the tree.
func (t *Tree) FolderSizes(dir string) map[string]int64 {
	if !withinRoot(t.Root.Name, dir) {
		return nil
	}
	n := t.Root
	for name := range pathNames(t.Root.Name, dir) {
		children := n.Children()
		i := slices.IndexFunc(children, func(c *Node) bool { return c.IsDir && c.Name == name })
		if i < 0 {
			return nil
		}
		n = children[i]
	}
	sizes := map[string]int64{}
	for _, c := range n.Children() {
		if c.IsDir {
			sizes[c.Name] = c.Size()
		}
	}
	return sizes
}

// FolderSizes is like the one of a tree, without the folders smaller than
// MinChange.
func (p *Past) FolderSizes(dir string) map[string]int64 {
	e := p.at(dir)
	if e == nil || !e.IsDir {
		return nil
	}
	sizes := map[string]int64{}
	for _, c := range e.Children {
		if c.IsDir {
			sizes[c.Name] = c.Size
		}
	}
	return sizes
}

// pathNames returns the names that lead from root to path, which is within it.
func pathNames(root, path string) iter.Seq[string] {
	return strings.FieldsFuncSeq(path[len(root):], func(r rune) bool { return r == '/' })
}
