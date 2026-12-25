package scan

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// sharing is how a file shares its blocks with others, as reported by APFS.
// The zero value is a file that shares nothing.
type sharing struct {
	shared  bool   // may share blocks with other files
	private int64  // bytes no other file uses; only meaningful if shared
	cloneID uint64 // the same for files that share all their blocks
	clones  uint32 // files with this cloneID, itself included; 0 if unknown
}

// Space is what some files and directories take up on disk.
type Space struct {
	Size int64 // counting every clone in full, like Node.Size
	Free int64 // the most that deleting them can free
}

// Measure reads the files and directories at paths as they are now. Unlike
// Size, Free counts blocks shared by APFS clones once, and leaves out data that
// clones or hard links elsewhere keep. No path may be inside another.
func Measure(ctx context.Context, paths ...string) (Space, error) {
	w := &freeWalk{
		slots:  make(chan struct{}, Workers-1),
		links:  map[uint64]uint32{},
		groups: map[uint64]*cloneGroup{},
	}
	for _, path := range paths {
		if err := w.root(ctx, path); err != nil {
			return Space{}, err
		}
	}
	return Space{Size: w.size, Free: w.total()}, ctx.Err()
}

type cloneGroup struct {
	size  int64
	found uint32 // members inside the walk
	all   uint32 // members anywhere
}

type freeWalk struct {
	s     *scanner
	wg    sync.WaitGroup
	slots chan struct{} // one per extra goroutine

	mu     sync.Mutex
	links  map[uint64]uint32 // paths found to each hard-linked inode
	groups map[uint64]*cloneGroup
	size   int64 // of every file found
	own    int64 // bytes only the files found use

	// Files that share some blocks, with no telling with whom.
	partial       int
	partialShared int64
}

// root adds one of the paths asked for.
func (w *freeWalk) root(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	w.s = &scanner{ctx: ctx, dev: uint64(info.Sys().(*syscall.Stat_t).Dev), sharing: true}
	if info.IsDir() {
		w.dir(path)
		w.wg.Wait()
		return ctx.Err()
	}
	name, found := filepath.Base(path), false
	_, err = w.s.readDir(filepath.Dir(path), func(e entry) {
		if string(e.name) == name {
			found = true
			w.add(e)
		}
	})
	if err == nil && !found {
		err = os.ErrNotExist
	}
	return err
}

// dir adds everything below path. Directories that can't be read add nothing.
func (w *freeWalk) dir(path string) {
	var subdirs []string
	var files []entry
	w.s.readDir(path, func(e entry) {
		switch {
		case !e.isDir:
			e.name = nil // not valid after this callback
			files = append(files, e)
		case !e.mount:
			subdirs = append(subdirs, childPath(path, string(e.name)))
		}
	})
	w.mu.Lock()
	for _, e := range files {
		w.add(e)
	}
	w.mu.Unlock()

	for _, sub := range subdirs {
		if w.s.ctx.Err() != nil {
			return
		}
		select {
		case w.slots <- struct{}{}:
			w.wg.Go(func() {
				w.dir(sub)
				<-w.slots
			})
		default:
			w.dir(sub)
		}
	}
}

func (w *freeWalk) add(e entry) {
	if e.nlink > 1 {
		w.links[e.ino]++
		if w.links[e.ino] == 1 {
			w.size += e.size
		}
		if w.links[e.ino] < e.nlink {
			return // another path keeps the data, unless it turns up too
		}
	} else {
		w.size += e.size
	}
	switch sh := e.sharing; {
	case !sh.shared:
		w.own += e.size
	case sh.clones > 1:
		g := w.groups[sh.cloneID]
		if g == nil {
			g = &cloneGroup{size: e.size, all: sh.clones}
			w.groups[sh.cloneID] = g
		}
		g.found++
	default:
		private := min(sh.private, e.size)
		w.own += private
		w.partial++
		w.partialShared += e.size - private
	}
}

func (w *freeWalk) total() int64 {
	total := w.own
	for _, g := range w.groups {
		if g.found >= g.all { // otherwise a clone elsewhere keeps the blocks
			total += g.size
		}
	}
	// What a single file shares, it shares with files elsewhere. Several may
	// share with each other, and then each block is in at least two of them.
	if w.partial > 1 {
		total += w.partialShared / 2
	}
	return total
}
