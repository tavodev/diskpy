package scan

/*
#cgo noescape bulk
#cgo nocallback bulk
#cgo nocallback regular_file_size
#include <sys/attr.h>
#include <sys/stat.h>
#include <sys/vnode.h>
#include <errno.h>
#include <stdlib.h>
#include <unistd.h>

// bulk fills buf with packed attributes for the next batch of entries in the
// directory fd. It returns the entry count, 0 at the end, or -errno.
static int bulk(int fd, void *buf, size_t size, int sharing) {
	struct attrlist al = {0};
	al.bitmapcount = ATTR_BIT_MAP_COUNT;
	al.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_NAME | ATTR_CMN_ERROR |
		ATTR_CMN_OBJTYPE | ATTR_CMN_FILEID;
	al.dirattr = ATTR_DIR_MOUNTSTATUS;
	al.fileattr = ATTR_FILE_LINKCOUNT | ATTR_FILE_ALLOCSIZE;
	uint64_t options = 0;
	if (sharing) {
		al.forkattr = ATTR_CMNEXT_PRIVATESIZE | ATTR_CMNEXT_CLONEID |
			ATTR_CMNEXT_EXT_FLAGS | ATTR_CMNEXT_CLONE_REFCNT;
		options = FSOPT_ATTR_CMN_EXTENDED;
	}
	int n = getattrlistbulk(fd, &al, buf, size, options);
	if (n < 0 && errno == EINVAL && sharing) { // a macOS without clone counts
		al.forkattr &= ~ATTR_CMNEXT_CLONE_REFCNT;
		n = getattrlistbulk(fd, &al, buf, size, options);
	}
	return n < 0 ? -errno : n;
}

// Use the same allocated size as the bulk reader. The packed buffer follows
// getattrlist's attribute order and four-byte alignment.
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
	} result;
	if (getattrlist(path, &al, &result, sizeof(result), FSOPT_NOFOLLOW_ANY) < 0 ||
	    result.length != sizeof(result) ||
	    (result.returned.commonattr & al.commonattr) != al.commonattr ||
	    (result.returned.fileattr & al.fileattr) != al.fileattr ||
	    (uint64_t)result.dev != device || result.type != VREG || result.links != 1) {
		return -1;
	}
	return result.size;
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
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)

	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	buf := *bp
	var sharing C.int
	if s.sharing {
		sharing = 1
	}

	for {
		if err := s.ctx.Err(); err != nil {
			return skipped, err
		}
		n := C.bulk(C.int(fd), unsafe.Pointer(&buf[0]), C.size_t(len(buf)), sharing)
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
	extAttrs := le.Uint32(b[20:]) // zero unless sharing was asked for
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
	if attrs&C.ATTR_CMNEXT_PRIVATESIZE != 0 {
		sh.private = int64(le.Uint64(b[p:]))
		p += 8
	}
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
