package scan

import (
	"context"
	"sync"
	"sync/atomic"
)

// Free returns the most space that deleting n, and nothing else, can free. It is
// less than its size if it shares data with something outside of it, or if it
// has several copies of the same data. The free space of a directory is not the
// sum of its entries': clones of each other free nothing one by one.
func (t *Tree) Free(n *Node) int64 {
	if n.IsDir {
		return max(0, n.Size()-(*t.kept.Load())[n])
	}
	d, _ := t.details.of(n)
	size := n.Size()
	if d.linked {
		var paths uint32
		if size, paths = t.links.inode(n); paths > 1 {
			return 0 // another path keeps it
		}
	}
	switch {
	case d.cloneID == 0:
		return size
	case d.clones > 1:
		return 0 // a clone keeps it
	default:
		return min(d.private, size)
	}
}

// FreeEntries is like Node.SortedEntries, with what each entry frees instead of
// its size.
func (t *Tree) FreeEntries(n *Node) ([]SizedNode, int64) {
	children := n.Children()
	entries := make([]SizedNode, len(children))
	var total int64
	for i, c := range children {
		entries[i] = SizedNode{c, t.Free(c)}
		total += entries[i].Size
	}
	return sortSized(entries), total
}

// copies is a set of files with the same data: the clones of a file, or the
// paths to an inode. Deleting a directory frees it if all of them are inside.
type copies struct {
	size  int64
	top   *Node // deepest directory with all the ones found; at depth 0, any
	depth int   // of top
	found uint32
	all   uint32
}

// level is a directory being walked by settleFree, with its totals so far.
type level struct {
	dir  *Node
	kept int64 // bytes of files below that deleting dir doesn't free

	// Files that share some blocks, with no telling with whom.
	partial       int
	partialShared int64
}

// settleFree works out what deleting each directory frees, in one walk of the
// tree. Call it with no scan running.
func (t *Tree) settleFree() {
	kept := map[*Node]int64{}
	if t.Root.IsDir {
		t.walkKept(t.Root.Children(), t.Root, func(dir *Node, bytes int64) { kept[dir] = bytes })
	}
	t.kept.Store(&kept)
}

// FreeTogether returns the most space that deleting all of nodes can free, which
// is more than the sum of each if they share data. None may be inside another.
func (t *Tree) FreeTogether(nodes ...*Node) int64 {
	var size, kept int64
	for _, n := range nodes {
		size += n.Size()
	}
	all := &Node{IsDir: true}
	t.walkKept(nodes, all, func(dir *Node, bytes int64) {
		if dir == all {
			kept = bytes
		}
	})
	return max(0, size-kept)
}

// walkKept calls report with top, a directory with the given entries, and each
// directory below it, if deleting it would leave some of its data in use.
func (t *Tree) walkKept(entries []*Node, top *Node, report func(dir *Node, bytes int64)) {
	t.links.mu.Lock()
	defer t.links.mu.Unlock()
	d := t.details
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.chunks) == 0 {
		return
	}

	var levels []level // the directory being walked and its ancestors
	clones := map[uint64]int32{}
	inodes := map[uint64]int32{}
	var sets []copies
	set := func(index map[uint64]int32, id uint64, size int64, all uint32) *copies {
		i, ok := index[id]
		if !ok {
			i = int32(len(sets))
			sets = append(sets, copies{size: size, all: all})
			index[id] = i
		}
		return &sets[i]
	}
	// join adds a copy at a depth of levels, and reports whether it was the last.
	join := func(c *copies, depth int) bool {
		if c.found++; c.found == 1 {
			c.top, c.depth = levels[depth].dir, depth
		}
		for c.depth > 0 && (c.depth > depth || levels[c.depth].dir != c.top) {
			c.top, c.depth = c.top.Parent, c.depth-1
		}
		return c.found == max(1, c.all)
	}
	file := func(n *Node, v *detail) {
		depth := len(levels) - 1
		size := n.Size()
		if v.linked {
			// Its owner has the size, wherever it is, and nothing is freed until
			// every path is gone.
			levels[depth].kept += size
			ino, ok := t.links.byNode[n]
			if !ok {
				return
			}
			in := t.links.inodes[ino]
			size = in.size
			c := set(inodes, ino, size, in.nlink)
			if !join(c, depth) {
				return
			}
			depth = c.depth
			levels[depth].kept -= size
		}
		switch {
		case v.cloneID == 0:
		case v.clones > 1:
			levels[depth].kept += size
			if c := set(clones, v.cloneID, size, v.clones); join(c, depth) {
				levels[c.depth].kept -= c.size
			}
		default:
			levels[depth].partial++
			levels[depth].partialShared += size - min(v.private, size)
		}
	}
	var walk func(dir *Node, entries []*Node)
	walk = func(dir *Node, entries []*Node) {
		levels = append(levels, level{dir: dir})
		for _, n := range entries {
			if n.IsDir {
				walk(n, n.Children())
			} else if i := n.files.Load(); i != 0 {
				file(n, d.at(i))
			}
		}
		l := levels[len(levels)-1]
		levels = levels[:len(levels)-1]
		if k := l.kept + l.partialShared - sharedInside(l.partial, l.partialShared); k != 0 {
			report(dir, k)
		}
		if len(levels) > 0 {
			up := &levels[len(levels)-1]
			up.kept += l.kept
			up.partial += l.partial
			up.partialShared += l.partialShared
		}
	}
	walk(top, entries)
}

// sharedInside returns the most that files which share some blocks, bytes in
// all, can be sharing with each other. What a single one shares, it shares with
// files elsewhere. With several, each block is in at least two of them.
func sharedInside(files int, bytes int64) int64 {
	if files < 2 {
		return 0
	}
	return bytes / 2
}

// refreshClones brings up to date the files that an update didn't read but whose
// clones changed: making or deleting a copy changes the count of all the others.
// One that shares only some blocks with a changed copy can't be told apart, and
// keeps its private size until it's read again.
func (t *Tree) refreshClones(ctx context.Context) {
	d := t.details
	if len(d.fresh) == 0 && len(d.dropped) == 0 {
		return
	}
	t.syncPaths()
	ids := map[uint64][]*Node{}
	for id := range d.fresh {
		ids[id] = nil
	}
	for id := range d.dropped {
		ids[id] = nil
	}
	known := map[uint64]bool{} // in the tree before the update
	eachFile(t.Root, func(n *Node) {
		if i := n.files.Load(); i != 0 {
			if nodes, ok := ids[d.at(i).cloneID]; ok {
				ids[d.at(i).cloneID] = append(nodes, n)
				if i < d.mark {
					known[d.at(i).cloneID] = true
				}
			}
		}
	})

	// Any member of a set tells about all of them.
	var sets [][]*Node
	for id, nodes := range ids {
		if _, ok := d.dropped[id]; ok {
			known[id] = true
		}
		if len(nodes) > 0 {
			sets = append(sets, nodes)
		}
	}
	var mu sync.Mutex
	missing := map[uint64]struct{}{}
	sizes := map[int64]struct{}{}
	inParallel(ctx, len(sets), func(i int) {
		nodes := sets[i]
		id := d.at(nodes[0].files.Load()).cloneID
		var sh sharing
		for {
			var ok bool
			if sh, ok = fileSharing(nodes[0].Path()); ok && sh.cloneID == id {
				break
			}
			if nodes = nodes[1:]; len(nodes) == 0 { // changed again since
				return
			}
		}
		if !sh.shared {
			sh = sharing{}
		}
		d.mu.Lock()
		for _, n := range nodes {
			v := d.at(n.files.Load())
			v.cloneID, v.private, v.clones = sh.cloneID, sh.private, sh.clones
		}
		d.mu.Unlock()
		if !known[sh.cloneID] && int(sh.clones) > t.countInodes(nodes) {
			mu.Lock()
			missing[sh.cloneID] = struct{}{}
			sizes[t.dataSize(nodes[0])] = struct{}{}
			mu.Unlock()
		}
	})
	if len(missing) == 0 {
		return
	}

	// The original of a new clone may have been read when it shared nothing.
	var candidates []*Node
	eachFile(t.Root, func(n *Node) {
		i := n.files.Load()
		if i != 0 && d.at(i).cloneID != 0 {
			return
		}
		size := n.Size()
		if i != 0 {
			size = t.dataSize(n)
		}
		if _, ok := sizes[size]; ok {
			candidates = append(candidates, n)
		}
	})
	var w detailWriter
	inParallel(ctx, len(candidates), func(i int) {
		sh, ok := fileSharing(candidates[i].Path())
		if !ok || !sh.shared {
			return
		}
		if _, ok := missing[sh.cloneID]; ok {
			v := detail{cloneID: sh.cloneID, private: sh.private, clones: sh.clones}
			mu.Lock()
			defer mu.Unlock()
			if j := candidates[i].files.Load(); j != 0 {
				d.mu.Lock()
				v.linked = d.at(j).linked
				*d.at(j) = v
				d.mu.Unlock()
			} else {
				w.put(d, candidates[i], v)
			}
		}
	})
}

// countInodes returns how many files nodes are, as several may be paths to one.
func (t *Tree) countInodes(nodes []*Node) int {
	count := 0
	seen := map[uint64]struct{}{}
	for _, n := range nodes {
		if ino, linked := t.links.ino(n); linked {
			if _, ok := seen[ino]; ok {
				continue
			}
			seen[ino] = struct{}{}
		}
		count++
	}
	return count
}

// dataSize returns the size of the data of a file, also for the paths to an
// inode that don't carry it.
func (t *Tree) dataSize(n *Node) int64 {
	if d, _ := t.details.of(n); d.linked {
		size, _ := t.links.inode(n)
		return size
	}
	return n.Size()
}

// syncPaths gives all the paths to an inode the detail that was read last, as an
// update may have read only some of them.
func (t *Tree) syncPaths() {
	d := t.details
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, in := range t.links.inodes {
		var last uint32
		for _, n := range in.nodes {
			last = max(last, n.files.Load())
		}
		if last < d.mark {
			continue
		}
		for _, n := range in.nodes {
			if v := d.at(n.files.Load()); *v != *d.at(last) {
				if v.cloneID != 0 {
					d.dropped[v.cloneID] = struct{}{}
				}
				*v = *d.at(last)
			}
		}
	}
}

func eachFile(dir *Node, fn func(*Node)) {
	for _, n := range dir.Children() {
		if n.IsDir {
			eachFile(n, fn)
		} else {
			fn(n)
		}
	}
}

// inParallel calls fn with 0 to n-1, unless ctx is cancelled.
func inParallel(ctx context.Context, n int, fn func(int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(Workers, n) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				fn(i)
			}
		})
	}
	wg.Wait()
}
