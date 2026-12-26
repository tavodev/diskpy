package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tavodev/diskpy/internal/scan"
)

const (
	treeExt = ".tree"
	tempExt = ".tmp"
)

// cachePath returns where the tree for root is stored between runs.
func cachePath(root string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(dir, "diskpy", hex.EncodeToString(sum[:8])+treeExt), nil
}

func hasCache(root string) bool {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	path, err := cachePath(root)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

func loadCache(root string) (*scan.Tree, uint64, error) {
	path, err := cachePath(root)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	t, stamp, err := scan.Load(f)
	if err == nil && t.Root.Name != root {
		err = os.ErrNotExist // hash collision
	}
	return t, stamp, err
}

// saveCache keeps t for the next run. Without it, that just takes a full scan,
// so failures are ignored.
func saveCache(t *scan.Tree, stamp uint64) {
	path, err := cachePath(t.Root.Name)
	if err != nil {
		return
	}
	writeCache(path, func(w io.Writer) error { return scan.Save(w, t, stamp) })
}

// touchCache marks the tree for root as in use, see pruneCache.
func touchCache(root string, now time.Time) {
	if path, err := cachePath(root); err == nil {
		os.Chtimes(path, now, now)
	}
}

// scanned is a folder with a cached tree.
type scanned struct {
	root string
	at   time.Time // last scan
}

// recentScans returns the folders with a cached tree that still exist, the last
// one scanned first.
func recentScans() []scanned {
	path, err := cachePath("/")
	if err != nil {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*"+treeExt))
	var scans []scanned
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		root, err := scan.LoadRoot(f)
		info, serr := f.Stat() // touchCache keeps its time up to date
		f.Close()
		if err != nil || serr != nil || !isDir(root) {
			continue
		}
		scans = append(scans, scanned{root, info.ModTime()})
	}
	slices.SortFunc(scans, func(a, b scanned) int { return b.at.Compare(a.at) })
	return scans
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// writeCache writes to a temp file and renames it, so readers never see a
// partial file.
func writeCache(path string, save func(io.Writer) error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(path), "*"+tempExt)
	if err != nil {
		return
	}
	err = save(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
}
