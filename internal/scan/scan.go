// Package scan walks a directory tree in parallel and builds a size-annotated tree.
package scan

import (
	"cmp"
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
)

// Workers is the number of goroutines listing directories concurrently.
var Workers = defaultWorkers()

func defaultWorkers() int {
	if runtime.GOOS == "darwin" {
		// More concurrent bulk reads contend in APFS, and fewer leave it idle.
		// See also openSlots.
		// Measured on a 14-core M4 Pro with cmd/bench -w, idle and under load.
		return min(8, runtime.GOMAXPROCS(0))
	}
	return runtime.NumCPU() * 2
}

// Node is a file or directory in the scanned tree. All methods are safe to
// call while a scan is still filling the tree in.
type Node struct {
	Name     string
	Parent   *Node
	children atomic.Pointer[[]*Node] // published once, when the dir is listed
	size     atomic.Int64            // bytes allocated on disk, grows during a scan
	files    atomic.Uint32           // files in this directory's subtree; in a file, see details
	IsDir    bool
}

func (n *Node) Size() int64 { return n.size.Load() }

func (n *Node) Files() uint32 {
	if !n.IsDir {
		return 1
	}
	return n.files.Load()
}

// addUp adds to the totals of n and all its ancestors. Deltas may be negative.
func (n *Node) addUp(bytes, files int64) {
	if bytes == 0 && files == 0 {
		return
	}
	for d := n; d != nil; d = d.Parent {
		if bytes != 0 {
			d.size.Add(bytes)
		}
		if files != 0 {
			d.files.Add(uint32(files)) // two's complement: negative files subtract
		}
	}
}

// Children returns the entries listed so far, in directory order.
func (n *Node) Children() []*Node {
	if c := n.children.Load(); c != nil {
		return *c
	}
	return nil
}

func (n *Node) setChildren(children []*Node) {
	if len(children) == 0 {
		n.children.Store(nil)
		return
	}
	n.children.Store(&children)
}

// Sorted returns a copy of n's children, largest first.
func (n *Node) Sorted() []*Node {
	entries, _ := n.SortedEntries()
	out := make([]*Node, len(entries))
	for i, e := range entries {
		out[i] = e.Node
	}
	return out
}

// SizedNode pairs a child with the size it had when the list was sorted.
type SizedNode struct {
	Node *Node
	Size int64
}

// SortedEntries snapshots the children by descending size and sums their sizes.
func (n *Node) SortedEntries() ([]SizedNode, int64) {
	children := n.Children()
	entries := make([]SizedNode, len(children))
	var total int64
	ordered := true
	previous := int64(math.MaxInt64)
	for i, c := range children {
		size := c.Size()
		entries[i] = SizedNode{c, size}
		total += max(0, size)
		ordered = ordered && previous >= size
		previous = size
	}
	if !ordered {
		entries = sortSized(entries)
	}
	return entries, total
}

// sortSized sorts entries, largest first. It may use another slice for it.
func sortSized(entries []SizedNode) []SizedNode {
	if len(entries) >= 16_384 {
		return radixSortSizes(entries)
	}
	slices.SortFunc(entries, func(a, b SizedNode) int { return cmp.Compare(b.Size, a.Size) })
	return entries
}

// Path returns the absolute path of the node.
func (n *Node) Path() string {
	if n.Parent == nil {
		return n.Name
	}
	return filepath.Join(n.Parent.Path(), n.Name)
}

// Tree is a scanned directory tree plus what keeping it up to date needs.
// Its methods must not be called while a scan or rescan is updating it.
type Tree struct {
	Root       *Node
	links      *links
	unreadable *unreadable
	details    *details
	kept       atomic.Pointer[map[*Node]int64] // what deleting a directory doesn't free, if anything
}

func newTree(root *Node) *Tree {
	t := &Tree{Root: root, links: newLinks(), unreadable: newUnreadable(), details: &details{}}
	t.kept.Store(&map[*Node]int64{})
	return t
}

// Errors returns how many directories and entries in the tree could not be read.
func (t *Tree) Errors() int64 {
	t.unreadable.mu.Lock()
	defer t.unreadable.mu.Unlock()
	return t.unreadable.total
}

// Remove takes nodes out of the tree, e.g. after they were moved to the Trash.
// None may be the root or inside another. Data still reachable through a hard
// link elsewhere stays counted. Other goroutines can read the tree meanwhile.
func (t *Tree) Remove(nodes ...*Node) {
	for _, n := range nodes {
		parent := n.Parent
		children := slices.DeleteFunc(slices.Clone(parent.Children()), func(c *Node) bool { return c == n })
		parent.setChildren(children)
		parent.addUp(-n.Size(), -int64(n.Files()))
		t.links.drop(n)
		t.unreadable.drop(n)
	}
	t.links.recount(context.Background())
	t.links.settle()
	t.settleFree()
}

// Progress holds live counters, safe to read concurrently while a scan runs.
type Progress struct {
	Root    atomic.Pointer[Node] // set as soon as the scan starts
	Files   atomic.Int64
	Bytes   atomic.Int64
	Errors  atomic.Int64    // failures in this run only; see Tree.Errors
	Changed atomic.Bool     // an incremental update changed the cached tree
	Preview chan<- struct{} // optional buffered signal for the first batch of a wide root
}

// entry is one directory entry as reported by readDir.
type entry struct {
	name         []byte // only valid during the readDir callback
	isDir, mount bool
	size         int64 // allocated bytes (files only)
	ino          uint64
	nlink        uint32
	sharing      sharing
}

type job struct {
	node *Node
	path string
}

type scanner struct {
	ctx      context.Context
	progress *Progress
	dev      uint64
	attrs    atomic.Int32 // what the file system supports, see sharingAttrs

	// Pending directories, used as a stack so the walk stays depth-first and
	// the queue stays small.
	mu      sync.Mutex
	cond    *sync.Cond
	stack   []job
	pending int // queued + in progress

	links      *links
	unreadable *unreadable
	details    *details
}

// Scan walks root without following symlinks or crossing filesystem
// boundaries. The partial tree is available from p.Root while it runs.
func Scan(ctx context.Context, root string, p *Progress) (*Tree, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	n := &Node{Name: root, IsDir: info.IsDir()}
	if !n.IsDir {
		n.size.Store(st.Blocks * 512)
	}
	p.Root.Store(n)
	t := newTree(n)
	if !n.IsDir {
		return t, nil
	}

	s := newScanner(ctx, p, uint64(st.Dev), t)
	s.run([]job{{n, root}})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	t.links.settle()
	t.settleFree()
	return t, nil
}

func newScanner(ctx context.Context, p *Progress, dev uint64, t *Tree) *scanner {
	s := &scanner{
		ctx:        ctx,
		progress:   p,
		dev:        dev,
		links:      t.links,
		unreadable: t.unreadable,
		details:    t.details,
	}
	s.cond = sync.NewCond(&s.mu)
	return s
}

// run scans the given directories, and everything below them, with a pool of
// workers. It returns when all are done or the context is cancelled.
func (s *scanner) run(jobs []job) {
	if len(jobs) == 0 {
		return
	}
	s.stack = append(s.stack[:0], jobs...)
	s.pending = len(jobs)
	var wg sync.WaitGroup
	for range Workers {
		wg.Go(s.work)
	}
	wg.Wait()
}

func (s *scanner) work() {
	var a arena
	var scratch []*Node
	for {
		s.mu.Lock()
		for len(s.stack) == 0 && s.pending > 0 {
			s.cond.Wait()
		}
		if s.pending == 0 {
			s.mu.Unlock()
			return
		}
		j := s.stack[len(s.stack)-1]
		s.stack = s.stack[:len(s.stack)-1]
		s.mu.Unlock()

		var subdirs []job
		if s.ctx.Err() == nil {
			subdirs, scratch = s.list(j, &a, scratch[:0])
		}

		s.mu.Lock()
		s.stack = append(s.stack, subdirs...)
		s.pending += len(subdirs) - 1
		if len(subdirs) > 0 || s.pending == 0 {
			s.cond.Broadcast()
		}
		s.mu.Unlock()
	}
}

// childPath joins a directory path and an entry name. It is filepath.Join
// without the cleaning, which the scanner doesn't need.
func childPath(dir, name string) string {
	if strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

// recordErrors notes what the listing of dir could not read.
func (s *scanner) recordErrors(dir *Node, skipped int64, err error) {
	if err != nil {
		skipped++
	}
	s.progress.Errors.Add(skipped)
	s.unreadable.set(dir, skipped)
}

// list reads one directory, attaches its children and returns its
// subdirectories. scratch is a reusable buffer, returned for the next call.
func (s *scanner) list(j job, a *arena, scratch []*Node) ([]job, []*Node) {
	dir := j.node
	var subdirs []job
	var files, bytes int64
	var publishedFiles, publishedBytes int64
	publish := func() {
		dir.setChildren(a.children(scratch))
		dir.addUp(bytes-publishedBytes, files-publishedFiles)
		s.progress.Files.Add(files - publishedFiles)
		s.progress.Bytes.Add(bytes - publishedBytes)
		publishedFiles, publishedBytes = files, bytes
	}
	const previewEntries = 2048
	skipped, err := s.readDir(j.path, func(e entry) {
		child := a.node()
		child.Name, child.Parent, child.IsDir = a.str(e.name), dir, e.isDir
		scratch = append(scratch, child)

		if e.isDir {
			if !e.mount { // another filesystem: leave it empty
				subdirs = append(subdirs, job{child, childPath(j.path, child.Name)})
			}
		} else {
			files++
			a.details.set(s.details, child, &e)
			if e.nlink <= 1 || s.links.add(e.ino, e.size, e.nlink, child) {
				if e.size != 0 {
					child.size.Store(e.size)
					bytes += e.size
				}
			}
		}
		if len(scratch) == previewEntries {
			publish() // expose the first batch while a large directory is still being read
			if dir.Parent == nil {
				select {
				case s.progress.Preview <- struct{}{}:
				default:
				}
			}
		}
	})
	s.recordErrors(dir, skipped, err)
	if len(scratch) != previewEntries {
		publish()
	}
	return subdirs, scratch
}
