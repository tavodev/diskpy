package scan

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// Change describes a path modified since a tree was scanned.
type Change struct {
	Path      string
	Recursive bool // rescan the whole subtree, not just the entries
	File      bool // try refreshing this regular file before listing its parent
}

// ChangedDirs counts the distinct directories that changes touch. That, and not
// the number of changes, is what a Rescan costs: a build can write thousands of
// files in a few directories.
func ChangedDirs(changes []Change) int {
	dirs := map[string]struct{}{}
	for _, c := range changes {
		dir := c.Path
		if c.File && !c.Recursive {
			dir = filepath.Dir(dir)
		}
		dirs[dir] = struct{}{}
	}
	return len(dirs)
}

// Rescan brings a tree from an earlier scan up to date by re-listing only the
// changed directories; subdirectories that did not change keep their subtree.
// The tree is updated in place and stays readable while this runs. If it is
// cancelled, the tree is left partially updated and should be discarded.
func Rescan(ctx context.Context, t *Tree, changes []Change, p *Progress) error {
	root := t.Root
	info, err := os.Lstat(root.Name)
	if err != nil {
		return err
	}
	p.Root.Store(root)
	if len(changes) == 0 {
		return ctx.Err()
	}
	s := newScanner(ctx, p, uint64(info.Sys().(*syscall.Stat_t).Dev), t)
	t.links.fresh = map[uint64]uint32{}
	defer func() { t.links.fresh = nil }()
	t.details.begin()
	defer t.details.end()
	lookups := make(directoryLookups)
	dirs := s.updateFiles(root, changes, lookups)

	var jobs []job
	queued := map[*Node]bool{}   // will be scanned recursively
	relisted := map[*Node]bool{} // entries already refreshed
	covered := func(n *Node) bool {
		for d := n; d != nil; d = d.Parent {
			if queued[d] {
				return true
			}
		}
		return false
	}

	// Level by level, so a parent is refreshed before its descendants.
	// Directories at the same depth are disjoint and refreshed in parallel.
	for _, level := range byDepth(normalize(root.Name, dirs)) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if queued[root] {
			break
		}
		// Resolve first, then apply full rescans, so a directory is never
		// relisted when an ancestor is being rescanned in the same round.
		type resolved struct {
			node      *Node
			recursive bool
		}
		var todo []resolved
		for _, c := range level {
			n, exact := lookups.find(root, c.Path)
			if !n.IsDir {
				continue
			}
			todo = append(todo, resolved{n, c.Recursive || !exact})
		}
		for _, r := range todo {
			if r.recursive && !covered(r.node) && !relisted[r.node] {
				s.reset(r.node)
				p.Changed.Store(true)
				queued[r.node] = true
				jobs = append(jobs, job{r.node, r.node.Path()})
			}
		}
		var targets []*Node
		for _, r := range todo {
			if !r.recursive && !covered(r.node) && !relisted[r.node] {
				relisted[r.node] = true
				p.Changed.Store(true)
				targets = append(targets, r.node)
			}
		}
		for _, j := range s.relistAll(targets) {
			queued[j.node] = true
			jobs = append(jobs, j)
		}
	}
	s.run(jobs)
	if err := ctx.Err(); err != nil {
		return err
	}
	t.links.adopt(ctx, root, s.dev, t.details)
	if err := ctx.Err(); err != nil {
		return err
	}
	t.links.recount(ctx)
	t.links.settle()
	if p.Changed.Load() {
		t.refreshClones(ctx)
		t.settleFree()
	}
	return ctx.Err()
}

// updateFiles applies precise size changes before any directory listings
// replace nodes. Ambiguous events go through the normal directory scan.
func (s *scanner) updateFiles(root *Node, changes []Change, lookups directoryLookups) []Change {
	if !slices.ContainsFunc(changes, func(c Change) bool { return c.File && !c.Recursive }) {
		return changes
	}
	var dirs []Change
	files := make(map[string][]string)
	for _, c := range changes {
		if !c.File || c.Recursive {
			dirs = append(dirs, c)
			continue
		}
		path := filepath.Clean(c.Path)
		if path == root.Name && !root.IsDir {
			s.updateFile(root, path)
			continue
		}
		if path == root.Name || !withinRoot(root.Name, path) {
			continue
		}
		dir := filepath.Dir(path)
		files[dir] = append(files[dir], filepath.Base(path))
	}
	if len(files) == 0 || !root.IsDir {
		return dirs
	}

	for _, c := range dirs {
		delete(files, filepath.Clean(c.Path))
	}
	for dir, names := range files {
		if s.ctx.Err() != nil {
			break
		}
		parent, exact := lookups.find(root, dir)
		if !exact || !s.updateChildren(parent, dir, names) {
			dirs = append(dirs, Change{Path: dir})
		}
	}
	return dirs
}

func (s *scanner) updateChildren(parent *Node, dir string, names []string) bool {
	children := parent.Children()
	if len(names) == 1 {
		for _, n := range children {
			if n.Name == names[0] {
				return s.updateFile(n, childPath(dir, n.Name))
			}
		}
		return false
	}
	pending := make(map[string]struct{}, len(names))
	for _, name := range names {
		pending[name] = struct{}{}
	}
	for _, n := range children {
		if _, ok := pending[n.Name]; !ok {
			continue
		}
		if !s.updateFile(n, childPath(dir, n.Name)) {
			return false
		}
		delete(pending, n.Name)
		if len(pending) == 0 {
			return true
		}
	}
	return false
}

func (s *scanner) updateFile(n *Node, path string) bool {
	if n.IsDir || s.ctx.Err() != nil {
		return false
	}
	// No listing workers are active yet.
	if n.files.Load() != 0 { // shares data with others: read the directory again
		return false
	}
	size, ok := regularFileSize(path, s.dev)
	if !ok {
		return false
	}
	if delta := size - n.Size(); delta != 0 {
		n.addUp(delta, 0)
		s.progress.Changed.Store(true)
	}
	s.progress.Files.Add(1)
	s.progress.Bytes.Add(size)
	return true
}

// relistAll refreshes dirs concurrently and returns their new subdirectories.
func (s *scanner) relistAll(dirs []*Node) []job {
	var mu sync.Mutex
	var jobs []job
	next := make(chan *Node)
	var wg sync.WaitGroup
	for range min(Workers, len(dirs)) {
		wg.Go(func() {
			var a arena
			for d := range next {
				subdirs := s.relist(d, d.Path(), &a)
				mu.Lock()
				jobs = append(jobs, subdirs...)
				mu.Unlock()
			}
		})
	}
	for _, d := range dirs {
		next <- d
	}
	close(next)
	wg.Wait()
	return jobs
}

// byDepth groups changes that are already sorted by depth.
func byDepth(changes []Change) [][]Change {
	var levels [][]Change
	depth := -1
	for _, c := range changes {
		if d := pathDepth(c.Path); d != depth {
			levels = append(levels, nil)
			depth = d
		}
		levels[len(levels)-1] = append(levels[len(levels)-1], c)
	}
	return levels
}

// normalize keeps the changes inside root, merges duplicates and orders them
// by depth.
func normalize(root string, changes []Change) []Change {
	byPath := map[string]bool{}
	for _, c := range changes {
		p := filepath.Clean(c.Path)
		if !withinRoot(root, p) {
			continue
		}
		byPath[p] = byPath[p] || c.Recursive
	}
	out := make([]Change, 0, len(byPath))
	for p, r := range byPath {
		out = append(out, Change{Path: p, Recursive: r})
	}
	slices.SortFunc(out, func(a, b Change) int {
		return cmp.Or(
			cmp.Compare(pathDepth(a.Path), pathDepth(b.Path)),
			strings.Compare(a.Path, b.Path))
	})
	return out
}

func withinRoot(root, path string) bool {
	rel, ok := strings.CutPrefix(path, root)
	return ok && (rel == "" || rel[0] == '/' || root == "/")
}

func pathDepth(path string) int {
	if path == "/" {
		return 0
	}
	return strings.Count(path, "/")
}

type directoryLookup struct {
	children *[]*Node
	scans    int
	byName   map[string]*Node
}

// directoryLookups indexes wide directories only after repeated lookups.
// A relist publishes a new child slice, invalidating any previous index.
type directoryLookups map[*Node]directoryLookup

func (lookups directoryLookups) child(n *Node, name string) *Node {
	children := n.children.Load()
	if children == nil {
		return nil
	}
	const minChildren = 64
	const maxLinearScans = 4
	if len(*children) >= minChildren {
		index := lookups[n]
		if index.children != children {
			index = directoryLookup{children: children}
		}
		if index.byName != nil {
			return index.byName[name]
		}
		if index.scans == maxLinearScans {
			index.byName = make(map[string]*Node)
			for _, c := range *children {
				if c.IsDir {
					index.byName[c.Name] = c
				}
			}
			lookups[n] = index
			return index.byName[name]
		}
		index.scans++
		lookups[n] = index
	}
	for _, c := range *children {
		if c.IsDir && c.Name == name {
			return c
		}
	}
	return nil
}

// find returns the directory at path, or its deepest existing directory
// ancestor with exact set to false. path must be inside the tree rooted at n.
func (lookups directoryLookups) find(n *Node, path string) (node *Node, exact bool) {
	rel := strings.Trim(strings.TrimPrefix(path, n.Name), "/")
	if rel == "" {
		return n, true
	}
	for name := range strings.SplitSeq(rel, "/") {
		c := lookups.child(n, name)
		if c == nil {
			return n, false
		}
		n = c
	}
	return n, true
}

// reset empties a directory and removes its totals from its ancestors.
func (s *scanner) reset(n *Node) {
	s.links.drop(n)
	s.unreadable.drop(n)
	s.details.drop(n)
	size, files := n.Size(), int64(n.Files())
	n.children.Store(nil)
	n.addUp(-size, -files)
}

// relist refreshes the entries of dir. Subdirectories that still exist keep
// their subtree; new ones are returned to be scanned.
func (s *scanner) relist(dir *Node, path string, a *arena) []job {
	old := map[string]*Node{}
	for _, c := range dir.Children() {
		if c.IsDir {
			old[c.Name] = c
		} else {
			s.links.drop(c) // files are always replaced
			s.details.drop(c)
		}
	}

	var children []*Node
	var subdirs []job
	var bytes, files int64         // new files
	var keptBytes, keptFiles int64 // reused subtrees
	skipped, err := s.readDir(path, func(e entry) {
		if e.isDir {
			if o, ok := old[string(e.name)]; ok {
				delete(old, o.Name)
				children = append(children, o)
				keptBytes += o.Size()
				keptFiles += int64(o.Files())
				return
			}
		}
		child := a.node()
		child.Name, child.Parent, child.IsDir = a.str(e.name), dir, e.isDir
		children = append(children, child)
		if e.isDir {
			if !e.mount {
				subdirs = append(subdirs, job{child, childPath(path, child.Name)})
			}
			return
		}
		files++
		a.details.set(s.details, child, &e)
		if e.nlink > 1 && !s.links.add(e.ino, e.size, e.nlink, child) {
			return
		}
		if e.size != 0 {
			child.size.Store(e.size)
		}
		bytes += e.size
	})
	s.recordErrors(dir, skipped, err)
	for _, gone := range old {
		s.links.drop(gone)
		s.unreadable.drop(gone)
		s.details.drop(gone)
	}

	delta := bytes + keptBytes - dir.Size()
	deltaFiles := files + keptFiles - int64(dir.Files())
	dir.setChildren(a.children(children))
	dir.addUp(delta, deltaFiles)
	s.progress.Files.Add(files)
	s.progress.Bytes.Add(bytes)
	return subdirs
}
