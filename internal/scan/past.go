package scan

import (
	"cmp"
	"compress/gzip"
	"encoding/gob"
	"io"
	"slices"
	"strings"
	"time"
)

// MinChange is the smallest change that comparing with the past can show.
// Entries smaller than this aren't kept: that makes a summary of a whole disk
// hundreds of times smaller than its tree.
const MinChange = 1 << 20

// Past is a summary of a tree as it was some time ago: the size of every entry
// of at least MinChange.
type Past struct {
	Root  string // path of the scanned folder
	Taken time.Time
	Entry PastEntry
}

// PastEntry is a file or directory in a Past.
type PastEntry struct {
	Name     string
	Size     int64
	IsDir    bool
	Children []PastEntry
}

// Summarize returns a summary of a finished tree.
func Summarize(t *Tree, taken time.Time) *Past {
	var walk func(n *Node) PastEntry
	walk = func(n *Node) PastEntry {
		e := PastEntry{Name: n.Name, Size: n.Size(), IsDir: n.IsDir}
		for _, c := range n.Children() {
			if c.Size() >= MinChange {
				e.Children = append(e.Children, walk(c))
			}
		}
		return e
	}
	return &Past{Root: t.Root.Name, Taken: taken, Entry: walk(t.Root)}
}

// Save writes p to w.
func (p *Past) Save(w io.Writer) error {
	z := gzip.NewWriter(w)
	if err := gob.NewEncoder(z).Encode(p); err != nil {
		return err
	}
	return z.Close()
}

// LoadPast reads a summary written by Save.
func LoadPast(r io.Reader) (*Past, error) {
	z, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	var p Past
	if err := gob.NewDecoder(z).Decode(&p); err != nil {
		return nil, err
	}
	// Reading to the end checks the checksum.
	if _, err := io.Copy(io.Discard, z); err != nil {
		return nil, err
	}
	return &p, nil
}

// Difference is how much an entry of a directory grew or shrank.
type Difference struct {
	Name  string
	Node  *Node // nil if it is gone
	IsDir bool  // as it is now, or as it was if it is gone
	Now   int64
	Then  int64 // 0 if it was not there, or was smaller than MinChange
}

// Delta is positive if the entry grew.
func (d Difference) Delta() int64 { return d.Now - d.Then }

// Compare returns the entries of dir that changed by at least MinChange since p
// was taken: first the ones that grew the most, last the ones that shrank the
// most. Entries are matched by path, so a renamed one shows up as gone under
// its old name and as new under the other.
func (p *Past) Compare(dir *Node) []Difference {
	then := map[string]PastEntry{}
	if e := p.at(dir); e != nil {
		for _, c := range e.Children {
			then[c.Name] = c
		}
	}
	var out []Difference
	add := func(d Difference) {
		if delta := d.Delta(); delta >= MinChange || delta <= -MinChange {
			out = append(out, d)
		}
	}
	for _, n := range dir.Children() {
		add(Difference{Name: n.Name, Node: n, IsDir: n.IsDir, Now: n.Size(), Then: then[n.Name].Size})
		delete(then, n.Name)
	}
	for name, e := range then {
		add(Difference{Name: name, IsDir: e.IsDir, Then: e.Size})
	}
	slices.SortFunc(out, func(a, b Difference) int {
		return cmp.Or(cmp.Compare(b.Delta(), a.Delta()), strings.Compare(a.Name, b.Name))
	})
	return out
}

// Then returns the size of the directory dir when p was taken, 0 if unknown.
func (p *Past) Then(dir *Node) int64 {
	if e := p.at(dir); e != nil {
		return e.Size
	}
	return 0
}

// at returns the entry for dir, or nil.
func (p *Past) at(dir *Node) *PastEntry {
	if dir.Parent == nil {
		if dir.Name != p.Root {
			return nil
		}
		return &p.Entry
	}
	parent := p.at(dir.Parent)
	if parent == nil {
		return nil
	}
	for i := range parent.Children {
		if parent.Children[i].Name == dir.Name {
			return &parent.Children[i]
		}
	}
	return nil
}
