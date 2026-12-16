package library

import (
	"crypto/md5"
	"encoding/hex"
	"io"
	"os"
)

func FileMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// KOReaderPartialMD5 computes KOReader's partial MD5 hash (util.partialMD5):
// reads up to 1024 bytes at offsets 0, 1024, 4096, 16384, ..., 1024<<(2*10).
func KOReaderPartialMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	buf := make([]byte, 1024)
	for i := -1; i <= 10; i++ {
		var offset int64
		if i >= 0 {
			offset = int64(1024) << (2 * uint(i))
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			break
		}
		n, err := io.ReadFull(f, buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
