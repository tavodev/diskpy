//go:build !darwin

package scan

import (
	"os"
	"syscall"
)

func regularFileSize(path string, device uint64) (int64, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	st := info.Sys().(*syscall.Stat_t)
	return int64(st.Blocks) * 512, uint64(st.Dev) == device && st.Nlink == 1
}

func fileSharing(string) (sharing, bool) { return sharing{}, false }

// readDir is the portable fallback: readdir plus an lstat per entry. It returns
// how many entries could not be read.
func (s *scanner) readDir(path string, fn func(entry)) (skipped int64, err error) {
	entries, err := os.ReadDir(path)
	for _, de := range entries {
		info, err := de.Info()
		if err != nil {
			skipped++
			continue
		}
		st := info.Sys().(*syscall.Stat_t)
		fn(entry{
			name:  []byte(de.Name()),
			isDir: de.IsDir(),
			mount: de.IsDir() && uint64(st.Dev) != s.dev,
			size:  int64(st.Blocks) * 512,
			ino:   uint64(st.Ino),
			nlink: uint32(st.Nlink),
		})
	}
	return skipped, err
}
