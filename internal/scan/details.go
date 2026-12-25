package scan

import "sync"

// detail is what is known about a file that shares its data with others,
// through APFS clones or hard links. Most files have none.
type detail struct {
	cloneID uint64 // 0 if it shares nothing with clones
	private int64  // bytes no other file uses, if clones <= 1
	clones  uint32
	linked  bool // has several hard links, see links
}

const detailChunk = 512

// details holds the details of a tree's files. A file keeps the index of its own
// in Node.files, which only directories need otherwise, so the files that share
// nothing take no more memory. Those of removed files stay until the tree is
// saved and loaded again.
type details struct {
	mu     sync.Mutex
	chunks []*[detailChunk]detail

	// While an update runs: clone IDs read by it, and IDs of files it dropped.
	// Files elsewhere with those IDs have an outdated count. Nil in a full scan.
	fresh, dropped map[uint64]struct{}
	mark           uint32 // the update's own details have this index or more
}

// at returns the detail with index i, which must not be 0.
func (d *details) at(i uint32) *detail {
	i--
	return &d.chunks[i/detailChunk][i%detailChunk]
}

// of returns a copy of the detail of a file, and whether it has any.
func (d *details) of(n *Node) (detail, bool) {
	i := n.files.Load()
	if n.IsDir || i == 0 {
		return detail{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return *d.at(i), true
}

// begin starts recording what an update touches.
func (d *details) begin() {
	d.fresh, d.dropped = map[uint64]struct{}{}, map[uint64]struct{}{}
	d.mark = uint32(len(d.chunks))*detailChunk + 1
}

func (d *details) end() { d.fresh, d.dropped = nil, nil }

// drop notes the clone IDs in the subtree at n, which is leaving the tree.
func (d *details) drop(n *Node) {
	if d.dropped == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.chunks) == 0 {
		return
	}
	var walk func(n *Node)
	walk = func(n *Node) {
		if n.IsDir {
			for _, c := range n.Children() {
				walk(c)
			}
		} else if i := n.files.Load(); i != 0 {
			if id := d.at(i).cloneID; id != 0 {
				d.dropped[id] = struct{}{}
			}
		}
	}
	walk(n)
}

// detailWriter hands out details to one goroutine, a chunk at a time.
type detailWriter struct {
	chunk *[detailChunk]detail
	next  uint32 // index of the first free one
	left  int
}

// set stores what e shares, if anything, as the detail of n.
func (w *detailWriter) set(d *details, n *Node, e *entry) {
	if !e.sharing.shared && e.nlink <= 1 {
		return
	}
	v := detail{linked: e.nlink > 1}
	if e.sharing.shared {
		v.cloneID, v.private, v.clones = e.sharing.cloneID, e.sharing.private, e.sharing.clones
	}
	w.put(d, n, v)
	if d.fresh != nil && v.cloneID != 0 {
		d.mu.Lock()
		d.fresh[v.cloneID] = struct{}{}
		d.mu.Unlock()
	}
}

func (w *detailWriter) put(d *details, n *Node, v detail) {
	if w.left == 0 {
		w.chunk, w.left = new([detailChunk]detail), detailChunk
		d.mu.Lock()
		w.next = uint32(len(d.chunks))*detailChunk + 1
		d.chunks = append(d.chunks, w.chunk)
		d.mu.Unlock()
	}
	w.chunk[detailChunk-w.left] = v
	n.files.Store(w.next)
	w.next++
	w.left--
}
