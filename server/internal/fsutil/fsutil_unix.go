//go:build unix

package fsutil

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// CheckDirWritable reports whether dir is a writable directory without creating
// or removing probe files on disk (safe for GET/read-only endpoints).
func CheckDirWritable(dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	return unix.Access(dir, unix.W_OK) == nil
}
