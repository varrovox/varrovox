package fsutil_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varrovox/varrovox/server/internal/fsutil"
)

func TestExportArtifactEdgeCases(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "outside", "Book.m4b")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("m4b-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := fsutil.ExportArtifact(src, filepath.Join(tmp, "out", "m4b"), ""); err == nil {
		t.Fatal("expected error when export destination directory is empty")
	}
	destRoot := filepath.Join(tmp, "exports")
	dst, err := fsutil.ExportArtifact(src, filepath.Join(tmp, "out", "m4b"), destRoot)
	if err != nil {
		t.Fatalf("export artifact outside formatRoot: %v", err)
	}
	want := filepath.Join(destRoot, "Book.m4b")
	if dst != want {
		t.Fatalf("expected fallback to basename %q, got %q", want, dst)
	}
	if raw, err := os.ReadFile(dst); err != nil || string(raw) != "m4b-bytes" {
		t.Fatalf("unexpected exported content: %q err=%v", string(raw), err)
	}
}
