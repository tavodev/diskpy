package scan

/*
#cgo noescape bulk
#cgo nocallback bulk
#cgo noescape private_size
#cgo nocallback private_size
#cgo nocallback regular_file_size
#cgo nocallback file_sharing
#include <sys/attr.h>
#include <sys/stat.h>
#include <sys/vnode.h>
#include <errno.h>
#include <stdlib.h>
#include <unistd.h>

// bulk fills buf with packed attributes for the next batch of entries in the
// directory fd. It returns the entry count, 0 at the end, or -errno.
static int bulk(int fd, void *buf, size_t size, uint32_t sharing) {
	struct attrlist al = {0};
	al.bitmapcount = ATTR_BIT_MAP_COUNT;
	al.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_NAME | ATTR_CMN_ERROR |
		ATTR_CMN_OBJTYPE | ATTR_CMN_FILEID;
	al.dirattr = ATTR_DIR_MOUNTSTATUS;
	al.fileattr = ATTR_FILE_LINKCOUNT | ATTR_FILE_ALLOCSIZE;
	al.forkattr = sharing;
	int n = getattrlistbulk(fd, &al, buf, size, sharing ? FSOPT_ATTR_CMN_EXTENDED : 0);
	return n < 0 ? -errno : n;
}

// private_size returns the bytes of name, in the directory fd, that no other
// file uses, or -1. Reading it for every file would nearly double the time of a
// scan, so it isn't part of the bulk read.
static int64_t private_size(int fd, const void *name) {
	struct attrlist al = {0};
	al.bitmapcount = ATTR_BIT_MAP_COUNT;
	al.commonattr = ATTR_CMN_RETURNED_ATTRS;
	al.forkattr = ATTR_CMNEXT_PRIVATESIZE;
	struct __attribute__((packed)) {
		uint32_t length;
		attribute_set_t returned;
		int64_t size;
	} result;
	if (getattrlistat(fd, name, &al, &result, sizeof(result),
			FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) < 0 ||
	    result.length != sizeof(result) || result.returned.forkattr != al.forkattr) {
		return -1;
	}
	return result.size;
}

// regular_file_size returns the same allocated size as the bulk reader, or -1 if
// path is not a plain file on device that shares nothing with others. The packed
// buffer follows getattrlist's attribute order and four-byte alignment.
static int64_t regular_file_size(const char *path, uint64_t device) {
	struct attrlist al = {0};
	al.bitmapcount = ATTR_BIT_MAP_COUNT;
	al.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_DEVID | ATTR_CMN_OBJTYPE;
	al.fileattr = ATTR_FILE_LINKCOUNT | ATTR_FILE_ALLOCSIZE;
	struct __attribute__((packed)) {
		uint32_t length;
		attribute_set_t returned;
		dev_t dev;
		fsobj_type_t type;
		uint32_t links;
		int64_t size;
		uint64_t flags;
	} result;
	al.forkattr = ATTR_CMNEXT_EXT_FLAGS;
	if (getattrlist(path, &al, &result, sizeof(result),
			FSOPT_NOFOLLOW_ANY | FSOPT_ATTR_CMN_EXTENDED | FSOPT_PACK_INVAL_ATTRS) < 0 ||
	    result.length != sizeof(result) ||
	    (result.returned.commonattr & al.commonattr) != al.commonattr ||
	    (result.returned.fileattr & al.fileattr) != al.fileattr ||
	    (uint64_t)result.dev != device || result.type != VREG || result.links != 1 ||
	    (result.flags & EF_MAY_SHARE_BLOCKS)) {
		return -1;
	}
	return result.size;
}

typedef struct {
	int64_t private;
	uint64_t clone_id;
	uint64_t flags;
	uint32_t clones;
} sharing_info;

// file_sharing reads how the file at path shares its blocks. It returns 0, or -1.
static int file_sharing(const char *path, sharing_info *out) {
	struct attrlist al = {0};
	al.bitmapcount = ATTR_BIT_MAP_COUNT;
	al.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_OBJTYPE;
	al.forkattr = ATTR_CMNEXT_PRIVATESIZE | ATTR_CMNEXT_CLONEID |
		ATTR_CMNEXT_EXT_FLAGS | ATTR_CMNEXT_CLONE_REFCNT;
	struct __attribute__((packed)) {
		uint32_t length;
		attribute_set_t returned;
		fsobj_type_t type;
		int64_t private;
		uint64_t clone_id;
		uint64_t flags;
		uint32_t clones;
	} result;
	if (getattrlist(path, &al, &result, sizeof(result),
			FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) < 0 ||
	    result.length != sizeof(result) || result.returned.forkattr != al.forkattr ||
	    result.type != VREG) {
		return -1;
	}
	out->private = result.private;
	out->clone_id = result.clone_id;
	out->flags = result.flags;
	out->clones = result.clones;
	return 0;
}
*/
import "C"

import (
	"encoding/binary"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const bulkBufSize = 128 << 10

var bufPool = sync.Pool{New: func() any { b := make([]byte, bulkBufSize); return &b }}

var le = binary.LittleEndian

// openSlots limits how many directories are opened at once. Opening them is half
// the work of a scan, and APFS serializes much of it: with more at a time, each
// takes longer than what is gained. Reading entries scales further.
var openSlots = make(chan struct{}, 4)

// sharingAttrs has the attributes to ask for, best first. Older systems and
// other file systems may reject some of them.
var sharingAttrs = [...]C.uint32_t{
	C.ATTR_CMNEXT_CLONEID | C.ATTR_CMNEXT_EXT_FLAGS | C.ATTR_CMNEXT_CLONE_REFCNT,
	C.ATTR_CMNEXT_CLONEID | C.ATTR_CMNEXT_EXT_FLAGS,
	0,
}

// fileSharing reads how the file at path shares its blocks now.
func fileSharing(path string) (sharing, bool) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	var info C.sharing_info
	if C.file_sharing(p, &info) != 0 {
		return sharing{}, false
	}
	return sharing{
		shared:  info.flags&C.EF_MAY_SHARE_BLOCKS != 0,
		private: int64(info.private),
		cloneID: uint64(info.clone_id),
		clones:  uint32(info.clones),
	}, true
}

func regularFileSize(path string, device uint64) (int64, bool) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	size := int64(C.regular_file_size(p, C.uint64_t(device)))
	return size, size >= 0
}

// readDir lists path with getattrlistbulk: one syscall returns names, types and
// allocated sizes for many entries, instead of a readdir plus an lstat per entry.
// It returns how many entries could not be read.
func (s *scanner) readDir(path string, fn func(entry)) (skipped int64, err error) {
	openSlots <- struct{}{}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	<-openSlots
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)

	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	buf := *bp

	for {
		if err := s.ctx.Err(); err != nil {
			return skipped, err
		}
		n := C.bulk(C.int(fd), unsafe.Pointer(&buf[0]), C.size_t(len(buf)), sharingAttrs[s.attrs.Load()])
		if n == -C.EINVAL || n == -C.ENOTSUP {
			if a := s.attrs.Load(); int(a) < len(sharingAttrs)-1 {
				s.attrs.CompareAndSwap(a, a+1)
				continue
			}
		}
		if n < 0 {
			return skipped, syscall.Errno(-n)
		}
		if n == 0 {
			return skipped, nil
		}
		off := 0
		for range int(n) {
			e, ok := parseEntry(buf[off:])
			if ok {
				if e.sharing.shared && e.sharing.clones <= 1 {
					e.sharing.private = max(0, int64(C.private_size(C.int(fd), unsafe.Pointer(&e.name[0]))))
				}
				fn(e)
			} else {
				skipped++
			}
			off += int(le.Uint32(buf[off:]))
		}
	}
}

// parseEntry decodes one packed record. Fields appear only when set in the
// returned attribute set, in the order: error, then common, dir, file and
// extended attrs.
func parseEntry(b []byte) (e entry, ok bool) {
	common := le.Uint32(b[4:])
	dirAttrs := le.Uint32(b[12:])
	fileAttrs := le.Uint32(b[16:])
	extAttrs := le.Uint32(b[20:]) // zero if the file system has none
	p := 4 + 20                   // length + attribute_set_t

	if common&C.ATTR_CMN_ERROR != 0 {
		if le.Uint32(b[p:]) != 0 {
			return e, false
		}
		p += 4
	}
	if common&C.ATTR_CMN_NAME != 0 {
		nameOff := int(int32(le.Uint32(b[p:])))
		nameLen := int(le.Uint32(b[p+4:]))
		e.name = b[p+nameOff : p+nameOff+nameLen-1] // drop NUL
		p += 8
	}
	if common&C.ATTR_CMN_OBJTYPE != 0 {
		e.isDir = le.Uint32(b[p:]) == C.VDIR
		p += 4
	}
	if common&C.ATTR_CMN_FILEID != 0 {
		e.ino = le.Uint64(b[p:])
		p += 8
	}
	if dirAttrs&C.ATTR_DIR_MOUNTSTATUS != 0 {
		e.mount = le.Uint32(b[p:])&C.DIR_MNTSTATUS_MNTPOINT != 0
		p += 4
	}
	if fileAttrs&C.ATTR_FILE_LINKCOUNT != 0 {
		e.nlink = le.Uint32(b[p:])
		p += 4
	}
	if fileAttrs&C.ATTR_FILE_ALLOCSIZE != 0 {
		e.size = int64(le.Uint64(b[p:]))
		p += 8
	}
	if extAttrs != 0 {
		e.sharing = parseSharing(b[p:], extAttrs)
	}
	return e, len(e.name) > 0
}

func parseSharing(b []byte, attrs uint32) (sh sharing) {
	p := 0
	if attrs&C.ATTR_CMNEXT_CLONEID != 0 {
		sh.cloneID = le.Uint64(b[p:])
		p += 8
	}
	if attrs&C.ATTR_CMNEXT_EXT_FLAGS != 0 {
		// Without this flag the private size means little: it leaves out
		// resource forks, where compressed files keep their data.
		sh.shared = le.Uint64(b[p:])&C.EF_MAY_SHARE_BLOCKS != 0
		p += 8
	}
	if attrs&C.ATTR_CMNEXT_CLONE_REFCNT != 0 {
		sh.clones = le.Uint32(b[p:])
	}
	return sh
}
