package scan

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFolderSizes(t *testing.T) {
	root := t.TempDir()
	for path, size := range map[string]int{"a/b/big": 2 << 20, "a/c/small": 4096, "a/file": 2 << 20} {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := Scan(context.Background(), root, &Progress{})
	if err != nil {
		t.Fatal(err)
	}
	past := Summarize(tree, time.Now())
	for _, tc := range []struct {
		dir        string
		tree, past map[string]int64
	}{
		{root, map[string]int64{"a": 4<<20 + 4096}, map[string]int64{"a": 4<<20 + 4096}},
		{root + "/a", map[string]int64{"b": 2 << 20, "c": 4096}, map[string]int64{"b": 2 << 20}},
		{root + "/a/b", map[string]int64{}, map[string]int64{}},
		{root + "/a/file", nil, nil},
		{root + "/gone", nil, nil},
		{root + "x", nil, nil},
		{"/", nil, nil},
	} {
		if got := tree.FolderSizes(tc.dir); !maps.Equal(got, tc.tree) || (got == nil) != (tc.tree == nil) {
			t.Errorf("tree, %s: %v, want %v", tc.dir, got, tc.tree)
		}
		if got := past.FolderSizes(tc.dir); !maps.Equal(got, tc.past) || (got == nil) != (tc.past == nil) {
			t.Errorf("summary, %s: %v, want %v", tc.dir, got, tc.past)
		}
	}

	var file bytes.Buffer
	if err := Save(&file, tree, 1); err != nil {
		t.Fatal(err)
	}
	data := file.Bytes()
	if got, err := LoadRoot(bytes.NewReader(data)); got != root || err != nil {
		t.Errorf("root %q, %v, want %q", got, err, root)
	}
	for _, n := range []int{0, 5, 13, 14, 20} {
		if got, err := LoadRoot(bytes.NewReader(data[:n])); err == nil {
			t.Errorf("read the root %q from %d bytes", got, n)
		}
	}
	data[0]++
	if _, err := LoadRoot(bytes.NewReader(data)); err == nil {
		t.Error("read the root of another format")
	}
}
