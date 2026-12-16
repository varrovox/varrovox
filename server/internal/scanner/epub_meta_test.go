package scanner

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

func makeOversizedPNGHeader(width, height uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // color type RGB
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(ihdr)))
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("IHDR"))
	_, _ = crc.Write(ihdr[:])
	_ = binary.Write(&buf, binary.BigEndian, crc.Sum32())
	return buf.Bytes()
}

func TestWriteCoverThumbnailRejectsDecompressionBombDimensions(t *testing.T) {
	coversDir := filepath.Join(t.TempDir(), "covers")
	bomb := makeOversizedPNGHeader(50000, 50000)

	if got := writeCoverThumbnail(coversDir, "bomb", bomb); got != "" {
		t.Fatalf("expected oversized PNG dimensions rejected, got %q", got)
	}
	entries, _ := os.ReadDir(coversDir)
	if len(entries) != 0 {
		t.Fatalf("expected no cover thumbnail written for oversized PNG, got %d files", len(entries))
	}
}
