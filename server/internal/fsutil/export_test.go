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

	// Refuses to overwrite a symlink inside destRoot or follow a symlinked parent outside destRoot.
	outsideTarget := filepath.Join(tmp, "victim.txt")
	_ = os.WriteFile(outsideTarget, []byte("keep-me"), 0o644)
	symFile := filepath.Join(destRoot, "Link.m4b")
	if err := os.Symlink(outsideTarget, symFile); err == nil {
		srcLink := filepath.Join(tmp, "out", "m4b", "Link.m4b")
		_ = os.MkdirAll(filepath.Dir(srcLink), 0o755)
		_ = os.WriteFile(srcLink, []byte("new-bytes"), 0o644)
		if _, err := fsutil.ExportArtifact(srcLink, filepath.Join(tmp, "out", "m4b"), destRoot); err == nil {
			t.Fatal("expected error refusing to overwrite symlink destination")
		}
		if got, _ := os.ReadFile(outsideTarget); string(got) != "keep-me" {
			t.Fatalf("symlink target was modified: %q", string(got))
		}
	}
	outsideDir := filepath.Join(tmp, "outside-dir")
	_ = os.MkdirAll(outsideDir, 0o755)
	symDir := filepath.Join(destRoot, "Author")
	if err := os.Symlink(outsideDir, symDir); err == nil {
		srcNested := filepath.Join(tmp, "out", "m4b", "Author", "Escaped.m4b")
		_ = os.MkdirAll(filepath.Dir(srcNested), 0o755)
		_ = os.WriteFile(srcNested, []byte("escape-bytes"), 0o644)
		if _, err := fsutil.ExportArtifact(srcNested, filepath.Join(tmp, "out", "m4b"), destRoot); err == nil {
			t.Fatal("expected error refusing to export through escaping directory symlink")
		}
	}
}
