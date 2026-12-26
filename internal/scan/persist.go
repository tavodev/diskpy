package scan

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"path/filepath"
	"strings"
)

// File layout: magic, 8-byte stamp, then nodes in pre-order. Each node is a
// kind byte, a uvarint-prefixed name, and then the allocated size for a file, or
// the child count for a directory, preceded by its error count if it could not
// be fully read. After its size, a hard-linked file has its inode and number of
// links, and one that shares data with clones has their ID and number, and its
// private size.
// Directory totals are recomputed on load.
const magic = "DSKP\x04"

const (
	kindFile = iota
	kindDir
	kindLink
	kindDirErrors
	kindShared
	kindSharedLink
)

var errCorrupt = errors.New("scan: corrupt tree file")

// Save writes a finished tree to w, with an opaque stamp (e.g. an FSEvents id).
func Save(w io.Writer, t *Tree, stamp uint64) error {
	t.links.mu.Lock()
	defer t.links.mu.Unlock()
	t.unreadable.mu.Lock()
	defer t.unreadable.mu.Unlock()
	t.details.mu.Lock()
	defer t.details.mu.Unlock()
	bw := bufio.NewWriterSize(w, 1<<20)
	bw.WriteString(magic)
	bw.Write(binary.LittleEndian.AppendUint64(nil, stamp))

	var write func(n *Node) error
	write = func(n *Node) error {
		if bw.Available() < len(n.Name)+1+7*binary.MaxVarintLen64 {
			if err := bw.Flush(); err != nil {
				return err
			}
		}
		var ino uint64
		var failed int64
		var shared detail
		kind := byte(kindFile)
		if n.IsDir {
			kind = kindDir
			if failed = t.unreadable.counts[n]; failed != 0 {
				kind = kindDirErrors
			}
		} else if i := n.files.Load(); i != 0 {
			shared = *t.details.at(i)
			var linked bool
			ino, linked = t.links.byNode[n]
			switch {
			case linked && shared.cloneID != 0:
				kind = kindSharedLink
			case linked:
				kind = kindLink
			case shared.cloneID != 0:
				kind = kindShared
			}
		}
		buf := append(bw.AvailableBuffer(), kind)
		buf = binary.AppendUvarint(buf, uint64(len(n.Name)))
		buf = append(buf, n.Name...)
		var children []*Node
		switch kind {
		case kindFile:
			buf = binary.AppendUvarint(buf, uint64(n.Size()))
		case kindShared:
			buf = binary.AppendUvarint(buf, uint64(n.Size()))
		case kindLink, kindSharedLink:
			buf = binary.AppendUvarint(buf, uint64(t.links.inodes[ino].size))
			buf = binary.AppendUvarint(buf, ino)
			buf = binary.AppendUvarint(buf, uint64(t.links.inodes[ino].nlink))
		case kindDir, kindDirErrors:
			if kind == kindDirErrors {
				buf = binary.AppendUvarint(buf, uint64(failed))
			}
			children = n.Children()
			buf = binary.AppendUvarint(buf, uint64(len(children)))
		}
		if kind == kindShared || kind == kindSharedLink {
			buf = binary.AppendUvarint(buf, shared.cloneID)
			buf = binary.AppendUvarint(buf, uint64(shared.clones))
			buf = binary.AppendUvarint(buf, uint64(shared.private))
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

// LoadRoot returns the path of the folder that a tree written by Save is of,
// without reading the rest.
func LoadRoot(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	var head [len(magic) + 8 + 1]byte // up to the kind of the root
	if _, err := io.ReadFull(br, head[:]); err != nil {
		return "", err
	}
	if string(head[:len(magic)]) != magic {
		return "", errCorrupt
	}
	size, err := binary.ReadUvarint(br)
	if err != nil {
		return "", err
	}
	if size > 1<<16 {
		return "", errCorrupt
	}
	name := make([]byte, size)
	if _, err := io.ReadFull(br, name); err != nil {
		return "", err
	}
	if !filepath.IsAbs(string(name)) {
		return "", errCorrupt
	}
	return string(name), nil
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
		if k == nil || k[0] > kindSharedLink {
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
		case kindShared, kindLink, kindSharedLink:
			var shared detail
			carries := true
			if kind != kindShared {
				ino, ok1 := input.uvarint()
				nlink, ok2 := input.uvarint()
				if !ok1 || !ok2 || nlink > math.MaxUint32 {
					return nil, errCorrupt
				}
				shared.linked = true
				carries = t.links.add(ino, int64(v), uint32(nlink), n)
			}
			if kind != kindLink {
				id, ok1 := input.uvarint()
				clones, ok2 := input.uvarint()
				private, ok3 := input.uvarint()
				if !ok1 || !ok2 || !ok3 || clones > math.MaxUint32 {
					return nil, errCorrupt
				}
				shared.cloneID, shared.clones, shared.private = id, uint32(clones), int64(private)
			}
			a.details.put(t.details, n, shared)
			if carries {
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
	t.settleFree()
	return t, stamp, nil
}
