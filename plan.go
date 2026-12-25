package main

import (
	"context"
	"time"

	"github.com/tavodev/diskpy/internal/fsevents"
	"github.com/tavodev/diskpy/internal/scan"
)

// maxChangedDirs is how many changed directories an incremental update handles
// before a full scan is likely faster.
const maxChangedDirs = 50_000

// plan is how to bring the results for a folder up to date.
type plan struct {
	tree    *scan.Tree    // to update with changes; nil asks for a full scan
	changes []scan.Change // since tree was current
	stamp   uint64        // FSEvents id the result will be current as of
}

func (p plan) full() bool { return p.tree == nil }

// run carries out p for root and returns the resulting tree, which is p.tree
// itself after an incremental update.
func (p plan) run(ctx context.Context, root string, progress *scan.Progress) (*scan.Tree, error) {
	if p.full() {
		return scan.Scan(ctx, root, progress)
	}
	return p.tree, scan.Rescan(ctx, p.tree, p.changes, progress)
}

// planner decides between an incremental update and a full scan. Its fields are
// where it gets the saved tree and the history of changes from.
type planner struct {
	load  func(root string) (*scan.Tree, uint64, error)
	now   func() uint64
	since func(root string, stamp uint64, timeout time.Duration) ([]scan.Change, error)
}

var systemPlanner = planner{load: loadCache, now: fsevents.Now, since: fsevents.Since}

// plan starts from tree, current as of stamp, or from the on-disk cache if tree
// is nil. A tree found in the cache is passed to onCached before asking for its
// changes, which can take a while.
func (pl planner) plan(root string, tree *scan.Tree, stamp uint64, onCached func(*scan.Tree)) plan {
	if tree == nil {
		var err error
		if tree, stamp, err = pl.load(root); err != nil {
			tree = nil
		} else {
			onCached(tree)
		}
	}

	p := pl.fullScan()
	if tree == nil {
		return p
	}
	changes, err := pl.since(root, stamp, 10*time.Second)
	if err != nil || scan.ChangedDirs(changes) > maxChangedDirs {
		return p
	}
	p.tree, p.changes = tree, changes
	return p
}

// fullScan plans a scan that ignores any earlier tree. It is the only way to see
// folders that became readable, as granting disk access leaves no history.
func (pl planner) fullScan() plan {
	// Taken before reading the history or the disk, so a change made meanwhile
	// is seen again next time instead of missed.
	return plan{stamp: pl.now()}
}

// reusable reports whether tree, the last one shown, can be the starting point
// for root. A tree is owned by the run updating it, and a cancelled run may
// still be touching its tree, so only a finished one is reused.
func reusable(tree *scan.Tree, root string, scanning bool) bool {
	return tree != nil && tree.Root.Name == root && !scanning
}
