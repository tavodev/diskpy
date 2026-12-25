package scan

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

const mib = 1 << 20

// data writes size random bytes, which APFS can't store in less space.
func data(t *testing.T, path string, size int) {
	t.Helper()
	b := make([]byte, size)
	rand.Read(b)
	write(t, path, 0)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func clone(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	err := unix.Clonefile(from, to, 0)
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("the file system has no clones")
	}
	if err != nil {
		t.Fatal(err)
	}
}

// overwrite replaces the first size bytes, which stop being shared.
func overwrite(t *testing.T, path string, size int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b := make([]byte, size)
	rand.Read(b)
	if _, err := f.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
}

func TestMeasure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root string)
		path  string
		want  int64
	}{
		{"plain files", func(t *testing.T, root string) {
			data(t, root+"/d/x", 2*mib)
			data(t, root+"/d/sub/y", 1*mib)
		}, "d", 3 * mib},
		{"plain file", func(t *testing.T, root string) {
			data(t, root+"/x", 2*mib)
			data(t, root+"/y", 1*mib)
		}, "x", 2 * mib},
		{"file with a clone", func(t *testing.T, root string) {
			data(t, root+"/x", 2*mib)
			clone(t, root+"/x", root+"/c")
		}, "x", 0},
		{"every clone", func(t *testing.T, root string) {
			data(t, root+"/d/x", 2*mib)
			clone(t, root+"/d/x", root+"/d/c1")
			clone(t, root+"/d/x", root+"/d/sub/c2")
		}, "d", 2 * mib},
		{"all clones but one", func(t *testing.T, root string) {
			data(t, root+"/d/x", 2*mib)
			clone(t, root+"/d/x", root+"/d/c1")
			clone(t, root+"/d/x", root+"/c2")
		}, "d", 0},
		{"changed clone", func(t *testing.T, root string) {
			data(t, root+"/x", 4*mib)
			clone(t, root+"/x", root+"/c")
			overwrite(t, root+"/c", 1*mib)
		}, "c", 1 * mib},
		{"both sides of a changed clone", func(t *testing.T, root string) {
			data(t, root+"/d/x", 4*mib)
			clone(t, root+"/d/x", root+"/d/c")
			overwrite(t, root+"/d/c", 1*mib)
		}, "d", 5 * mib},
		{"hard link kept elsewhere", func(t *testing.T, root string) {
			data(t, root+"/d/x", 2*mib)
			link(t, root+"/d/x", root+"/l")
		}, "d", 0},
		{"every hard link", func(t *testing.T, root string) {
			data(t, root+"/d/x", 2*mib)
			link(t, root+"/d/x", root+"/d/sub/l")
		}, "d", 2 * mib},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			got, err := Measure(context.Background(), filepath.Join(root, tc.path))
			if err != nil {
				t.Fatal(err)
			}
			if got.Free != tc.want {
				t.Errorf("got %.2f MiB, want %.2f", float64(got.Free)/mib, float64(tc.want)/mib)
			}
			// Alone, a scan of the same path counts the same size.
			if size := mustScan(t, filepath.Join(root, tc.path)).Root.Size(); got.Size != size {
				t.Errorf("size %d, want %d as in a scan", got.Size, size)
			}
		})
	}
}

func link(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(from, to); err != nil {
		t.Fatal(err)
	}
}

// Compressed files keep their data in the resource fork, which APFS leaves out
// of their private size.
func TestMeasureCompressed(t *testing.T) {
	root := t.TempDir()
	text := bytes.Repeat([]byte("compressible "), mib/4)
	if err := os.WriteFile(root+"/plain", text, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("ditto", "--hfsCompression", root+"/plain", root+"/packed").CombinedOutput(); err != nil {
		t.Fatalf("ditto: %v: %s", err, out)
	}
	var st unix.Stat_t
	if err := unix.Lstat(root+"/packed", &st); err != nil {
		t.Fatal(err)
	}
	if st.Flags&unix.UF_COMPRESSED == 0 {
		t.Skip("the file system did not compress the file")
	}
	got, err := Measure(context.Background(), root+"/packed")
	if want := st.Blocks * 512; err != nil || got.Free != want || got.Size != want || want == 0 {
		t.Errorf("got %+v, %v; want %d", got, err, want)
	}
}

// Clones in separate folders share their data with each other.
func TestMeasureSeveral(t *testing.T) {
	root := t.TempDir()
	data(t, root+"/a/x", 2*mib)
	clone(t, root+"/a/x", root+"/b/x")
	link(t, root+"/a/x", root+"/c")
	for _, tc := range []struct {
		paths []string
		want  int64
	}{
		{nil, 0},
		{[]string{"/a"}, 0},
		{[]string{"/a", "/b"}, 0}, // c is still there
		{[]string{"/a", "/b", "/c"}, 2 * mib},
	} {
		var paths []string
		for _, p := range tc.paths {
			paths = append(paths, root+p)
		}
		if got, err := Measure(context.Background(), paths...); err != nil || got.Free != tc.want {
			t.Errorf("%q: got %d, %v; want %d", tc.paths, got.Free, err, tc.want)
		}
	}
}

func TestMeasureErrors(t *testing.T) {
	root := t.TempDir()
	write(t, root+"/x", 10)
	if _, err := Measure(context.Background(), root+"/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, path := range []string{root, root + "/x"} {
		if _, err := Measure(ctx, path); !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled: %v", err)
		}
	}
}
