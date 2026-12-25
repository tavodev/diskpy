package scan

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"path/filepath"
	"strings"
)

// File layout: magic, 8-byte stamp, then nodes in pre-order. Each node is a
// kind byte, a uvarint-prefixed name, and then the allocated size for a file,
// the size and inode for a hard-linked file, or the child count for a
// directory, preceded by its error count if it could not be fully read.
// Directory totals are recomputed on load.
const magic = "DSKP\x03"

const (
	kindFile = iota
	kindDir
	kindLink
	kindDirErrors
)

var errCorrupt = errors.New("scan: corrupt tree file")

// Save writes a finished tree to w, with an opaque stamp (e.g. an FSEvents id).
func Save(w io.Writer, t *Tree, stamp uint64) error {
	t.links.mu.Lock()
	defer t.links.mu.Unlock()
	t.unreadable.mu.Lock()
	defer t.unreadable.mu.Unlock()
	bw := bufio.NewWriterSize(w, 1<<20)
	bw.WriteString(magic)
	bw.Write(binary.LittleEndian.AppendUint64(nil, stamp))

	hasLinks := len(t.links.byNode) != 0
	var write func(n *Node) error
	write = func(n *Node) error {
		if bw.Available() < len(n.Name)+1+3*binary.MaxVarintLen64 {
			if err := bw.Flush(); err != nil {
				return err
			}
		}
		var ino uint64
		var failed int64
		kind := byte(kindFile)
		if n.IsDir {
			kind = kindDir
			if failed = t.unreadable.counts[n]; failed != 0 {
				kind = kindDirErrors
			}
		} else if hasLinks {
			var linked bool
			if ino, linked = t.links.byNode[n]; linked {
				kind = kindLink
			}
		}
		buf := append(bw.AvailableBuffer(), kind)
		buf = binary.AppendUvarint(buf, uint64(len(n.Name)))
		buf = append(buf, n.Name...)
		var children []*Node
		switch kind {
		case kindFile:
			buf = binary.AppendUvarint(buf, uint64(n.Size()))
		case kindLink:
			buf = binary.AppendUvarint(buf, uint64(t.links.inodes[ino].size))
			buf = binary.AppendUvarint(buf, ino)
		case kindDir, kindDirErrors:
			if kind == kindDirErrors {
				buf = binary.AppendUvarint(buf, uint64(failed))
			}
			children = n.Children()
			buf = binary.AppendUvarint(buf, uint64(len(children)))
		}
		if _, err := bw.Write(buf); err != nil {
			return err
		}
		for _, c := range children {
			if err := write(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := write(t.Root); err != nil {
		return err
	}
	return bw.Flush()
}

// treeReader consumes a borrowed view of the reader's buffer. It advances the
// underlying reader only when it needs more data.
type treeReader struct {
	reader *bufio.Reader
	data   []byte
}

func (r *treeReader) fill(n int) {
	r.reader.Discard(r.reader.Buffered() - len(r.data))
	r.reader.Peek(n)
	r.data, _ = r.reader.Peek(r.reader.Buffered())
}

func (r *treeReader) take(n int) []byte {
	if len(r.data) < n {
		r.fill(n)
		if len(r.data) < n {
			return nil
		}
	}
	p := r.data[:n]
	r.data = r.data[n:]
	return p
}

func (r *treeReader) uvarint() (uint64, bool) {
	if len(r.data) != 0 && r.data[0] < 0x80 {
		v := r.data[0]
		r.data = r.data[1:]
		return uint64(v), true
	}
	if len(r.data) < binary.MaxVarintLen64 {
		r.fill(binary.MaxVarintLen64)
	}
	v, n := binary.Uvarint(r.data)
	if n <= 0 {
		return 0, false
	}
	r.data = r.data[n:]
	return v, true
}

// Load reads a tree written by Save and returns it with its stamp.
func Load(r io.Reader) (*Tree, uint64, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	var head [len(magic) + 8]byte
	if _, err := io.ReadFull(br, head[:]); err != nil {
		return nil, 0, err
	}
	if string(head[:len(magic)]) != magic {
		return nil, 0, errCorrupt
	}
	stamp := binary.LittleEndian.Uint64(head[len(magic):])

	var a arena
	t := newTree(nil)
	input := treeReader{reader: br}
	input.data, _ = br.Peek(br.Buffered())
	var read func(parent *Node) (*Node, error)
	read = func(parent *Node) (*Node, error) {
		k := input.take(1)
		if k == nil || k[0] > kindDirErrors {
			return nil, errCorrupt
		}
		kind := k[0]
		nameLen, ok := input.uvarint()
		if !ok || nameLen == 0 || nameLen > 1<<16 {
			return nil, errCorrupt
		}
		name := input.take(int(nameLen))
		if name == nil {
			return nil, errCorrupt
		}
		entryName := a.str(name)
		if parent == nil {
			if strings.IndexByte(entryName, 0) >= 0 || !filepath.IsAbs(entryName) || filepath.Clean(entryName) != entryName {
				return nil, errCorrupt
			}
		} else if entryName == "." || entryName == ".." ||
			strings.IndexByte(entryName, '/') >= 0 || strings.IndexByte(entryName, 0) >= 0 {
			return nil, errCorrupt
		}
		n := a.node()
		n.Name, n.Parent, n.IsDir = entryName, parent, kind == kindDir || kind == kindDirErrors

		v, ok := input.uvarint()
		if !ok {
			return nil, errCorrupt
		}
		switch kind {
		case kindFile:
			if v != 0 {
				n.size.Store(int64(v))
			}
			return n, nil
		case kindLink:
			ino, ok := input.uvarint()
			if !ok {
				return nil, errCorrupt
			}
			if t.links.add(ino, int64(v), 0, n) {
				n.size.Store(int64(v))
			}
			return n, nil
		case kindDirErrors:
			if v == 0 || v > 1<<32 {
				return nil, errCorrupt
			}
			t.unreadable.set(n, int64(v))
			if v, ok = input.uvarint(); !ok {
				return nil, errCorrupt
			}
		}
		if v > 1<<28 {
			return nil, errCorrupt
		}
		children := a.ptrSlice(int(v))
		var size int64
		var files uint32
		for i := range children {
			c, err := read(n)
			if err != nil {
				return nil, err
			}
			children[i] = c
			size += c.Size()
			files += c.Files()
		}
		if len(children) > 0 {
			n.children.Store(&children)
		}
		n.size.Store(size)
		n.files.Store(files)
		return n, nil
	}
	root, err := read(nil)
	if err != nil {
		return nil, 0, err
	}
	t.Root = root
	return t, stamp, nil
}
