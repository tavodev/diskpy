package scan

import "sync"

// unreadable counts, per directory, what its last listing could not read: the
// directory itself or some of its entries. It lives with the tree, so an
// incremental update still reports the failures in directories it didn't visit.
type unreadable struct {
	mu     sync.Mutex
	counts map[*Node]int64
	total  int64
}

func newUnreadable() *unreadable {
	return &unreadable{counts: map[*Node]int64{}}
}

// set replaces the count for the directory n.
func (u *unreadable) set(n *Node, count int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.total += count - u.counts[n]
	if count == 0 {
		delete(u.counts, n)
	} else {
		u.counts[n] = count
	}
}

// drop forgets the directories in the subtree at n, which is leaving the tree.
func (u *unreadable) drop(n *Node) {
	u.mu.Lock()
	defer u.mu.Unlock()
	var walk func(n *Node)
	walk = func(n *Node) {
		if !n.IsDir || len(u.counts) == 0 {
			return
		}
		u.total -= u.counts[n]
		delete(u.counts, n)
		for _, c := range n.Children() {
			walk(c)
		}
	}
	walk(n)
}
