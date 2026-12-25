package scan

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	const mb = 1 << 20
	root := t.TempDir()
	write(t, root+"/grown/sub/x", 2*mb)
	write(t, root+"/shrunk/x", 6*mb)
	write(t, root+"/removed/x", 3*mb)
	write(t, root+"/same", 2*mb)
	write(t, root+"/file-to-dir", 2*mb)
	write(t, root+"/small", 1000)
	write(t, root+"/was-small", 1000)
	write(t, root+"/old-name", 2*mb)
	taken := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	var buf bytes.Buffer
	if err := Summarize(mustScan(t, root), taken).Save(&buf); err != nil {
		t.Fatal(err)
	}
	saved := buf.Bytes()
	past, err := LoadPast(bytes.NewReader(saved))
	if err != nil {
		t.Fatal(err)
	}
	if !past.Taken.Equal(taken) || past.Root != root {
		t.Errorf("loaded %s from %v", past.Root, past.Taken)
	}

	if got := past.Compare(mustScan(t, root).Root); len(got) != 0 {
		t.Errorf("nothing changed, got %+v", got)
	}

	write(t, root+"/grown/sub/y", 8*mb)
	write(t, root+"/shrunk/x", 1*mb)
	os.RemoveAll(root + "/removed")
	write(t, root+"/added/x", 4*mb)
	os.Remove(root + "/file-to-dir")
	write(t, root+"/file-to-dir/x", 5*mb)
	write(t, root+"/small", 200_000)
	write(t, root+"/was-small", 2*mb)
	os.Rename(root+"/old-name", root+"/new-name")

	now := mustScan(t, root).Root
	show := func(diffs []Difference) []string {
		var out []string
		for _, d := range diffs {
			out = append(out, fmt.Sprintf("%s %+d gone=%v dir=%v", d.Name, d.Delta()/mb, d.Node == nil, d.IsDir))
		}
		return out
	}
	want := []string{
		"grown +8 gone=false dir=true",
		"added +4 gone=false dir=true",
		"file-to-dir +3 gone=false dir=true",
		"new-name +2 gone=false dir=false",
		"was-small +2 gone=false dir=false",
		"old-name -2 gone=true dir=false",
		"removed -3 gone=true dir=true",
		"shrunk -5 gone=false dir=true",
	}
	if got := show(past.Compare(now)); !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}

	grown := now.Sorted()[slicesIndex(now, "grown")]
	if got, want := show(past.Compare(grown)), []string{"sub +8 gone=false dir=true"}; !slices.Equal(got, want) {
		t.Errorf("in grown: got %q, want %q", got, want)
	}
	if got := past.Then(grown); got != 2*mb {
		t.Errorf("grown took %d, want 2 MiB", got)
	}
	added := now.Sorted()[slicesIndex(now, "added")]
	if got, want := show(past.Compare(added)), []string{"x +4 gone=false dir=false"}; !slices.Equal(got, want) {
		t.Errorf("in added: got %q, want %q", got, want)
	}

	for name, data := range map[string][]byte{
		"empty": nil, "garbage": []byte("not a summary"), "truncated": saved[:len(saved)-1],
	} {
		if _, err := LoadPast(bytes.NewReader(data)); err == nil {
			t.Errorf("%s: loaded without error", name)
		}
	}
}
