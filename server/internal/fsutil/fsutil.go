package fsutil

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	unsafePublishCharsRe = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
	safeSlugRe           = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
)

func ValidateSlug(slug string) error {
	if slug == "" || len(slug) > 200 || strings.Contains(slug, "..") || !safeSlugRe.MatchString(slug) {
		return fmt.Errorf("invalid slug %q", slug)
	}
	return nil
}

func IsSafeSubpath(root, rel string) bool {
	if rel == "" || filepath.IsAbs(rel) || strings.ContainsRune(rel, 0) {
		return false
	}
	cleaned := filepath.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return false
	}
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(filepath.Join(root, cleaned))
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.HasPrefix(absTarget, absRoot+string(filepath.Separator))
}

// ReadFileBounded reads up to maxBytes from path, failing without buffering an oversized file into memory.
func ReadFileBounded(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid maxBytes %d", maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", filepath.Base(path), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", filepath.Base(path), maxBytes)
	}
	return data, nil
}

// SafePublishName mirrors varrovox/package.py's safe_name() so Go and Python compute
// identical, traversal-safe directory and file names.
func SafePublishName(s string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(s), ": ", " - ")
	cleaned = unsafePublishCharsRe.ReplaceAllString(cleaned, "-")
	cleaned = strings.Trim(cleaned, " .")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "book"
	}
	return cleaned
}

func AtomicWriteFile(path string, data []byte) error {
	return AtomicWriteFileMode(path, data, 0, false)
}

// AtomicWriteFileMode atomically writes data to path, optionally setting file permissions and fsyncing.
func AtomicWriteFileMode(path string, data []byte, perm os.FileMode, syncFile bool) error {
	dir := filepath.Dir(path)
	dirPerm := os.FileMode(0o755)
	if perm != 0 && perm&0o077 == 0 {
		dirPerm = 0o700
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".varrovox-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if perm != 0 {
		if err := tmp.Chmod(perm); err != nil {
			_ = tmp.Close()
			cleanup()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if syncFile {
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			cleanup()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// EnsureNearestExistingParentInside checks that the deepest existing ancestor of candidatePath
// resolves (via EvalSymlinks) to a directory inside rootRes, preventing symlink escape during writes.
func EnsureNearestExistingParentInside(rootRes, candidatePath string) error {
	cur := filepath.Dir(candidatePath)
	for {
		if st, err := os.Lstat(cur); err == nil {
			if !st.IsDir() && (st.Mode()&os.ModeSymlink == 0) {
				return fmt.Errorf("destination parent %q is not a directory", cur)
			}
			res, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return fmt.Errorf("resolve destination parent %q: %w", cur, err)
			}
			if resSt, sErr := os.Stat(res); sErr != nil || !resSt.IsDir() {
				return fmt.Errorf("destination parent %q does not resolve to a directory", cur)
			}
			if !PathAtOrInsideDir(rootRes, res) {
				return fmt.Errorf("destination path %q escapes destination root", candidatePath)
			}
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("destination path %q has no existing ancestor inside root", candidatePath)
		}
		cur = parent
	}
}

// ExportArtifact copies a packaged .m4b or Readaloud .epub into destRoot preserving its
// <Author>/<Title (Year)>/<File> relative path under formatRoot (e.g. out/m4b or out/readaloud).
func ExportArtifact(srcPath, formatRoot, destRoot string) (string, error) {
	if destRoot == "" {
		return "", fmt.Errorf("export destination directory is not configured")
	}
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return "", err
	}
	rootRes, err := filepath.EvalSymlinks(destRoot)
	if err != nil {
		return "", fmt.Errorf("resolve export root: %w", err)
	}
	rel, err := filepath.Rel(formatRoot, srcPath)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		rel = filepath.Base(srcPath)
	}
	if !IsSafeSubpath(destRoot, rel) {
		return "", fmt.Errorf("export path %q escapes export root", rel)
	}
	dst := filepath.Join(destRoot, rel)
	if err := EnsureNearestExistingParentInside(rootRes, filepath.Join(rootRes, rel)); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if dirRes, err := filepath.EvalSymlinks(filepath.Dir(dst)); err != nil || !PathAtOrInsideDir(rootRes, dirRes) {
		return "", fmt.Errorf("export directory escapes export root")
	}
	if st, err := os.Lstat(dst); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to overwrite symlink %q", dst)
		}
		if st.IsDir() {
			return "", fmt.Errorf("export destination %q is a directory", dst)
		}
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".varrovox-export-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return dst, nil
}

func SHA256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FastFingerprintFile hashes file size + first 64 KB + last 64 KB so gigabyte audiobooks
// on NAS/ZFS fingerprint in milliseconds while detecting real content changes.
func FastFingerprintFile(filePath string) (string, error) {
	fp, _, _, err := FastFingerprintFileStat(filePath)
	return fp, err
}

// FastFingerprintFileStat computes the v1 fast fingerprint and returns (fingerprint, size, mtimeNS, err).
func FastFingerprintFileStat(filePath string) (string, int64, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, 0, err
	}
	size := st.Size()
	mtimeNS := st.ModTime().UnixNano()
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "v1:%d:", size)
	const sampleBytes = 64 * 1024
	if size <= sampleBytes*2 {
		if _, err := io.Copy(h, f); err != nil {
			return "", 0, 0, err
		}
		return hex.EncodeToString(h.Sum(nil)), size, mtimeNS, nil
	}
	buf := make([]byte, sampleBytes)
	if n, err := io.ReadFull(f, buf); err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", 0, 0, err
	} else {
		_, _ = h.Write(buf[:n])
	}
	if _, err := f.Seek(size-sampleBytes, io.SeekStart); err != nil {
		return "", 0, 0, err
	}
	if n, err := io.ReadFull(f, buf); err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", 0, 0, err
	} else {
		_, _ = h.Write(buf[:n])
	}
	return hex.EncodeToString(h.Sum(nil)), size, mtimeNS, nil
}

func ProbeDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".varrovox-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func FileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// SameFileOrPath reports whether a and b refer to the exact same path or underlying file
// (handling case-insensitive APFS/SMB volumes cleanly).
func SameFileOrPath(a, b string) bool {
	ca, cb := filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	if stA, errA := os.Stat(ca); errA == nil {
		if stB, errB := os.Stat(cb); errB == nil && os.SameFile(stA, stB) {
			return true
		}
	}
	return false
}

func PathStrictlyInsideDir(rootRes, targetRes string) bool {
	rel, err := filepath.Rel(rootRes, targetRes)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func PathAtOrInsideDir(rootRes, targetRes string) bool {
	rel, err := filepath.Rel(rootRes, targetRes)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// IsPathInsideDir resolves symlinks on both rootDir and targetPath and verifies targetPath
// is a regular file strictly inside rootDir.
func IsPathInsideDir(rootDir, targetPath string) (bool, error) {
	if strings.TrimSpace(rootDir) == "" || strings.TrimSpace(targetPath) == "" {
		return false, nil
	}
	rootRes, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return false, err
	}
	targetRes, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return false, err
	}
	st, err := os.Stat(targetRes)
	if err != nil || !st.Mode().IsRegular() {
		return false, err
	}
	return PathStrictlyInsideDir(rootRes, targetRes), nil
}

func PathsOverlap(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	if err1 != nil {
		ra = filepath.Clean(a)
	}
	rb, err2 := filepath.EvalSymlinks(b)
	if err2 != nil {
		rb = filepath.Clean(b)
	}
	if ra == rb {
		return true
	}
	return PathAtOrInsideDir(ra, rb) || PathAtOrInsideDir(rb, ra)
}
