//go:build !unix

package fsutil

import (
	"os"
	"strings"
)

// CheckDirWritable performs a non-mutating directory writability check on non-Unix platforms.
func CheckDirWritable(dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	return st.Mode().Perm()&0o200 != 0
}
