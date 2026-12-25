package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tavodev/diskpy/internal/scan"
)

func TestPlan(t *testing.T) {
	const (
		memoryStamp = 10
		cacheStamp  = 20
		nowStamp    = 30
	)
	root := tempRoot(t)
	memory, cached := mustScan(t, root), mustScan(t, root)
	unavailable := errors.New("unavailable")
	inDirs := func(n int) []scan.Change {
		changes := make([]scan.Change, n)
		for i := range changes {
			changes[i].Path = fmt.Sprintf("%s/%d", root, i)
		}
		return changes
	}
	sameDir := make([]scan.Change, maxChangedDirs+1)
	for i := range sameDir {
		sameDir[i] = scan.Change{Path: fmt.Sprintf("%s/%d", root, i), File: true}
	}

	for _, tc := range []struct {
		name     string
		memory   *scan.Tree
		cacheErr error
		changes  []scan.Change
		sinceErr error

		want  *scan.Tree // nil for a full scan
		calls []string
	}{
		{name: "tree in memory", memory: memory, changes: inDirs(2),
			want: memory, calls: []string{"now", "since 10"}},
		{name: "nothing changed", memory: memory, changes: []scan.Change{},
			want: memory, calls: []string{"now", "since 10"}},
		{name: "tree in cache", changes: inDirs(2),
			want: cached, calls: []string{"load", "show", "now", "since 20"}},
		{name: "no usable cache", cacheErr: os.ErrNotExist,
			calls: []string{"load", "now"}},
		{name: "no history for the tree in memory", memory: memory, sinceErr: unavailable,
			calls: []string{"now", "since 10"}},
		{name: "no history for the cache", sinceErr: unavailable,
			calls: []string{"load", "show", "now", "since 20"}},
		{name: "as many directories as allowed", memory: memory, changes: inDirs(maxChangedDirs),
			want: memory, calls: []string{"now", "since 10"}},
		{name: "too many directories", memory: memory, changes: inDirs(maxChangedDirs + 1),
			calls: []string{"now", "since 10"}},
		{name: "many files in one directory", memory: memory, changes: sameDir,
			want: memory, calls: []string{"now", "since 10"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			call := func(format string, args ...any) { calls = append(calls, fmt.Sprintf(format, args...)) }
			pl := planner{
				load: func(string) (*scan.Tree, uint64, error) {
					call("load")
					if tc.cacheErr != nil {
						return nil, 0, tc.cacheErr
					}
					return cached, cacheStamp, nil
				},
				now: func() uint64 { call("now"); return nowStamp },
				since: func(_ string, stamp uint64, _ time.Duration) ([]scan.Change, error) {
					call("since %d", stamp)
					return tc.changes, tc.sinceErr
				},
			}
			got := pl.plan(root, tc.memory, memoryStamp, func(shown *scan.Tree) {
				call("show")
				if shown != cached {
					t.Error("the tree shown is not the cached one")
				}
			})

			if got.tree != tc.want || got.full() != (tc.want == nil) {
				t.Errorf("tree = %p, full = %v; want tree %p", got.tree, got.full(), tc.want)
			}
			if got.stamp != nowStamp {
				t.Errorf("stamp = %d, want %d", got.stamp, nowStamp)
			}
			if tc.want != nil && !slices.Equal(got.changes, tc.changes) {
				t.Errorf("got %d changes, want %d", len(got.changes), len(tc.changes))
			}
			if !slices.Equal(calls, tc.calls) {
				t.Errorf("calls = %q, want %q", calls, tc.calls)
			}
		})
	}
}

func TestReusable(t *testing.T) {
	root := tempRoot(t)
	tree := mustScan(t, root)
	for _, tc := range []struct {
		name     string
		tree     *scan.Tree
		root     string
		scanning bool
		want     bool
	}{
		{"finished tree", tree, root, false, true},
		{"no tree", nil, root, false, false},
		{"another folder", tree, root + "/a", false, false},
		{"still being updated", tree, root, true, false},
	} {
		if got := reusable(tc.tree, tc.root, tc.scanning); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFullScanSeesNewAccess(t *testing.T) {
	useTempCache(t)
	root := tempRoot(t)
	private := filepath.Join(root, "private")
	write(t, filepath.Join(private, "x"), 50_000)
	write(t, filepath.Join(root, "y"), 9_000)
	lock(t, private)
	before := mustScan(t, root)
	if before.Errors() != 1 || before.Root.Files() != 1 {
		t.Fatalf("locked: %d errors, %d files; want 1 and 1", before.Errors(), before.Root.Files())
	}
	saveCache(before, 1)
	if err := os.Chmod(private, 0o755); err != nil {
		t.Fatal(err)
	}

	run := func(p plan) *scan.Tree {
		t.Helper()
		tree, err := p.run(context.Background(), root, &scan.Progress{})
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}

	// Granting Full Disk Access leaves no history, so an update can't tell.
	pl := planner{
		load:  loadCache,
		now:   func() uint64 { return 2 },
		since: func(string, uint64, time.Duration) ([]scan.Change, error) { return nil, nil },
	}
	if tree := run(pl.plan(root, nil, 0, func(*scan.Tree) {})); tree.Errors() != 1 {
		t.Errorf("update: %d errors, want the one from before", tree.Errors())
	}

	// A full scan doesn't look at the cache or the history: calling these panics.
	pl.load, pl.since = nil, nil
	p := pl.fullScan()
	if !p.full() || p.stamp != 2 {
		t.Errorf("full = %v, stamp = %d; want true and 2", p.full(), p.stamp)
	}
	if tree := run(p); tree.Errors() != 0 || tree.Root.Files() != 2 {
		t.Errorf("full scan: %d errors, %d files; want 0 and 2", tree.Errors(), tree.Root.Files())
	}
}

// lock makes path unreadable until the test ends.
func lock(t *testing.T, path string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o755) })
}
