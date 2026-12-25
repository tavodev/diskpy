package scan

import (
	"context"
	"os"
	"sync"
	"syscall"
)

// links tracks hard-linked files so data reachable by several paths is counted
// once: the owner of an inode carries its size, every other path has size 0.
// It lives with the tree, so updates and removals keep the accounting right.
type links struct {
	mu      sync.Mutex
	inodes  map[uint64]*inode
	byNode  map[*Node]uint64
	touched map[uint64]struct{} // inodes settle has to look at
	fresh   map[uint64]uint32   // link counts of inodes first seen in this update; nil in a full scan
}

type inode struct {
	size  int64 // allocated bytes, as last listed
	owner *Node // nil once the owner has been dropped
	nodes []*Node
	nlink uint32 // paths to it anywhere, as last read
}

func newLinks() *links {
	return &links{
		inodes:  map[uint64]*inode{},
		byNode:  map[*Node]uint64{},
		touched: map[uint64]struct{}{},
	}
}

// add records n as a path to ino and reports whether n owns the inode, i.e.
// should carry its size. A changed size is applied to the owner by settle.
func (l *links) add(ino uint64, size int64, nlink uint32, n *Node) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.byNode[n] = ino
	in := l.inodes[ino]
	if in == nil {
		l.inodes[ino] = &inode{size: size, owner: n, nodes: []*Node{n}, nlink: nlink}
		if l.fresh != nil {
			l.fresh[ino] = nlink
		}
		return true
	}
	in.nodes = append(in.nodes, n)
	in.nlink = nlink
	if in.size != size {
		in.size = size
		l.touched[ino] = struct{}{}
	}
	if in.owner == nil {
		in.owner = n
		return true
	}
	return false
}

// drop forgets the hard links in the subtree at n, which is leaving the tree.
// The caller takes n's size out of the totals.
func (l *links) drop(n *Node) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.byNode) == 0 {
		return
	}
	var walk func(n *Node)
	walk = func(n *Node) {
		if n.IsDir {
			for _, c := range n.Children() {
				walk(c)
			}
			return
		}
		ino, ok := l.byNode[n]
		if !ok {
			return
		}
		delete(l.byNode, n)
		in := l.inodes[ino]
		for i, o := range in.nodes {
			if o == n {
				in.nodes[i] = in.nodes[len(in.nodes)-1]
				in.nodes = in.nodes[:len(in.nodes)-1]
				break
			}
		}
		if in.owner == n {
			in.owner = nil
		}
		l.touched[ino] = struct{}{}
	}
	walk(n)
}

// recount reads again the number of links of the inodes that lost a path, as the
// paths left weren't necessarily read. Call it before settle.
func (l *links) recount(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var left []*inode
	for ino := range l.touched {
		if in := l.inodes[ino]; len(in.nodes) > 0 {
			left = append(left, in)
		}
	}
	inParallel(ctx, len(left), func(i int) {
		if info, err := os.Lstat(left[i].nodes[0].Path()); err == nil {
			left[i].nlink = uint32(info.Sys().(*syscall.Stat_t).Nlink)
		}
	})
}

// settle gives each inode whose owner was dropped to one of its remaining
// paths, and brings owners' sizes up to date. Call it with no scan running.
func (l *links) settle() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ino := range l.touched {
		in := l.inodes[ino]
		if len(in.nodes) == 0 {
			delete(l.inodes, ino)
			continue
		}
		if in.owner == nil {
			in.owner = in.nodes[0]
		}
		in.owner.addUp(in.size-in.owner.Size(), 0)
	}
	clear(l.touched)
}

// adopt finds files scanned when they had a single link, and so not tracked,
// that have got another one since. Until then their data is counted twice: by
// them and by the new path. It costs a walk of the tree in memory plus an lstat
// per file of the same size, and only when an update finds a new inode with
// paths unaccounted for. Call it before settle, with no scan running.
func (l *links) adopt(ctx context.Context, root *Node, dev uint64, d *details) {
	var w detailWriter
	l.mu.Lock()
	defer l.mu.Unlock()
	missing := map[uint64]uint32{} // paths left to find, by inode
	sizes := map[int64]struct{}{}
	for ino, nlink := range l.fresh {
		if in := l.inodes[ino]; int(nlink) > len(in.nodes) {
			missing[ino] = nlink - uint32(len(in.nodes))
			sizes[in.size] = struct{}{}
		}
	}

	var walk func(dir *Node, path string)
	walk = func(dir *Node, path string) {
		for _, n := range dir.Children() {
			if len(missing) == 0 || ctx.Err() != nil {
				return
			}
			if n.IsDir {
				walk(n, childPath(path, n.Name))
				continue
			}
			if _, ok := sizes[n.Size()]; !ok {
				continue
			}
			if _, tracked := l.byNode[n]; tracked {
				continue
			}
			info, err := os.Lstat(childPath(path, n.Name))
			if err != nil {
				continue
			}
			st := info.Sys().(*syscall.Stat_t)
			ino := uint64(st.Ino)
			if missing[ino] == 0 || uint64(st.Dev) != dev {
				continue
			}
			in := l.inodes[ino]
			in.nodes = append(in.nodes, n)
			l.byNode[n] = ino
			n.addUp(-n.Size(), 0) // the owner carries it
			if i := n.files.Load(); i != 0 {
				d.mu.Lock()
				d.at(i).linked = true
				d.mu.Unlock()
			} else {
				// If the inode has clones too, the path just read says so.
				w.put(d, n, *d.at(in.owner.files.Load()))
			}
			if missing[ino]--; missing[ino] == 0 {
				delete(missing, ino)
			}
		}
	}
	walk(root, root.Name)
}

// inode returns the size of the inode of n and how many paths it has.
func (l *links) inode(n *Node) (size int64, paths uint32) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if in := l.inodes[l.byNode[n]]; in != nil {
		return in.size, in.nlink
	}
	return n.Size(), 1
}

// ino returns the inode of n if it is a tracked hard link.
func (l *links) ino(n *Node) (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ino, ok := l.byNode[n]
	return ino, ok
}
