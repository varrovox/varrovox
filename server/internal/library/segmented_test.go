package library

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

func writeTestSegmentedEPUBBook(t *testing.T, entries map[string][]byte) (*Service, string) {
	t.Helper()
	svc, bdir := setupLib(t)
	if err := os.WriteFile(filepath.Join(bdir, "segments.json"), []byte(`{"chapters":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, method uint16, data []byte) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("mimetype", zip.Store, []byte("application/epub+zip"))
	for name, data := range entries {
		add(name, zip.Deflate, data)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bdir, "original.epub"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return svc, "demo"
}

func encodeUTF16WithBOM(s string, littleEndian bool) []byte {
	u16 := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(u16)*2)
	if littleEndian {
		out[0], out[1] = 0xFF, 0xFE
		for i, v := range u16 {
			binary.LittleEndian.PutUint16(out[2+i*2:], v)
		}
	} else {
		out[0], out[1] = 0xFE, 0xFF
		for i, v := range u16 {
			binary.BigEndian.PutUint16(out[2+i*2:], v)
		}
	}
	return out
}

func TestBuildEPUBManifestStripsUTF8BOMAndLeadingWhitespaceBeforeXMLDecl(t *testing.T) {
	bom := []byte{0xEF, 0xBB, 0xBF}
	containerXML := append(append([]byte{}, bom...), []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/9781434000316.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`)...)
	opfXML := append(append([]byte{}, bom...), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx"><itemref idref="ch1"/></spine>
</package>`)...)
	ncxXML := append(append([]byte{}, bom...), []byte("  \r\n<?xml version=\"1.0\"?>\r\n<ncx xmlns=\"http://www.daisy.org/z3986/2005/ncx/\"><navMap/></ncx>")...)

	svc, slug := writeTestSegmentedEPUBBook(t, map[string][]byte{
		"META-INF/container.xml":  containerXML,
		"OEBPS/9781434000316.opf": opfXML,
		"OEBPS/toc.ncx":           ncxXML,
		"OEBPS/ch1.xhtml":         []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello</p></body></html>`),
	})

	manifest, err := svc.BuildEPUBManifest(slug)
	if err != nil {
		t.Fatalf("BuildEPUBManifest: %v", err)
	}

	for _, name := range []string{"META-INF/container.xml", "OEBPS/9781434000316.opf", "OEBPS/toc.ncx"} {
		got, ok := manifest.Inline[name]
		if !ok {
			t.Fatalf("expected %q to be inlined", name)
		}
		if strings.HasPrefix(got, "\uFEFF") {
			t.Fatalf("inline %q still has leading BOM: %q", name, got[:min(30, len(got))])
		}
		if !strings.HasPrefix(got, "<?xml") {
			t.Fatalf("inline %q should start with <?xml, got %q", name, got[:min(30, len(got))])
		}
	}
}

func TestBuildEPUBManifestDecodesUTF16BootstrapXML(t *testing.T) {
	opf := `<?xml version="1.0" encoding="UTF-16"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
  </manifest>
  <spine toc="ncx"/>
</package>`
	ncx := `<?xml version="1.0" encoding="UTF-16"?><ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap/></ncx>`

	svc, slug := writeTestSegmentedEPUBBook(t, map[string][]byte{
		"META-INF/container.xml": []byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`),
		"OEBPS/book.opf":         encodeUTF16WithBOM(opf, true),
		"OEBPS/toc.ncx":          encodeUTF16WithBOM(ncx, false),
	})

	manifest, err := svc.BuildEPUBManifest(slug)
	if err != nil {
		t.Fatalf("BuildEPUBManifest: %v", err)
	}
	for _, name := range []string{"OEBPS/book.opf", "OEBPS/toc.ncx"} {
		got, ok := manifest.Inline[name]
		if !ok {
			t.Fatalf("expected %q to be inlined", name)
		}
		if strings.HasPrefix(got, "\uFEFF") || !strings.HasPrefix(got, "<?xml") {
			t.Fatalf("unexpected decoded UTF-16 XML for %q: %q", name, got[:min(40, len(got))])
		}
	}
}

func TestBuildEPUBManifestOmitsInvalidUTF8FromInline(t *testing.T) {
	containerXML := `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`
	opf := `<?xml version="1.0" encoding="utf-8"?>
<package version="2.0" xmlns="http://www.idpf.org/2007/opf">
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
  </manifest>
</package>`

	svc, slug := writeTestSegmentedEPUBBook(t, map[string][]byte{
		"META-INF/container.xml": []byte(containerXML),
		"OEBPS/book.opf":         []byte(opf),
		"OEBPS/toc.ncx":          {0xFF, 0x80, 0x81},
	})

	manifest, err := svc.BuildEPUBManifest(slug)
	if err != nil {
		t.Fatalf("BuildEPUBManifest: %v", err)
	}
	if _, ok := manifest.Inline["OEBPS/toc.ncx"]; ok {
		t.Fatal("expected invalid non-UTF-8 toc.ncx to be omitted from manifest.Inline")
	}
	if sz, ok := manifest.Sizes["OEBPS/toc.ncx"]; !ok || sz != 3 {
		t.Fatalf("expected invalid UTF-8 toc.ncx to remain listed in manifest.Sizes, got size=%d ok=%v", sz, ok)
	}
}

func TestEnsureSegmentedEPUBRejectsZipBombEntry(t *testing.T) {
	// 65 MiB of zeros compresses to ~65 KB in ZIP but exceeds the 64 MiB per-entry cap.
	bomb := make([]byte, 65<<20)
	svc, slug := writeTestSegmentedEPUBBook(t, map[string][]byte{
		"META-INF/container.xml": []byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`),
		"OEBPS/book.opf":         []byte(`<?xml version="1.0"?><package version="2.0" xmlns="http://www.idpf.org/2007/opf"><manifest/></package>`),
		"OEBPS/huge.bin":         bomb,
	})

	if _, err := svc.EnsureSegmentedEPUB(slug); err == nil {
		t.Fatal("expected EnsureSegmentedEPUB to reject entry exceeding 64 MiB uncompressed limit")
	}
	matches, _ := filepath.Glob(filepath.Join(svc.BooksDir, slug, "out", ".segmented-*.epub"))
	if len(matches) != 0 {
		t.Fatalf("expected temp segmented epub files cleaned up on error, found %v", matches)
	}
}

func TestTranscodeCacheConcurrencyLimitAndOrphanCancel(t *testing.T) {
	tc := NewTranscodeCache(t.TempDir(), 1)
	tc.MaxConcurrent = 2
	tc.OrphanCancelGrace = 50 * time.Millisecond

	var active atomic.Int32
	var maxSeen atomic.Int32
	cancelled := make(chan struct{}, 1)
	gate := make(chan struct{})
	tc.RunFn = func(ctx context.Context, srcPath, dstTmp string, bitRate, channels int) error {
		cur := active.Add(1)
		defer active.Add(-1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		select {
		case <-ctx.Done():
			select {
			case cancelled <- struct{}{}:
			default:
			}
			return ctx.Err()
		case <-gate:
			return os.WriteFile(dstTmp, []byte("m4a"), 0o644)
		}
	}

	// Caller disconnecting must cancel orphaned transcode after OrphanCancelGrace.
	cctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := tc.EnsureAAC(cctx, "/tmp/track-orphan.wma", "fp-orphan", 128000, 1)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected caller context.Canceled, got %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(1 * time.Second):
		t.Fatal("expected orphaned transcode job to be cancelled after grace window")
	}

	// Launching more than maxInflight (6) distinct tracks must fail fast with ErrTranscodeBusy
	// and never exceed MaxConcurrent (2) simultaneous ffmpeg executions.
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		fp := "fp-" + string(rune('a'+i))
		go func(fp string) {
			_, err := tc.EnsureAAC(context.Background(), "/tmp/"+fp+".wma", fp, 128000, 1)
			errs <- err
		}(fp)
	}
	time.Sleep(80 * time.Millisecond)
	if m := maxSeen.Load(); m > 2 {
		t.Fatalf("expected max 2 concurrent transcodes, observed %d", m)
	}
	close(gate)
	busyCount := 0
	for i := 0; i < 8; i++ {
		if errors.Is(<-errs, ErrTranscodeBusy) {
			busyCount++
		}
	}
	if busyCount == 0 {
		t.Fatal("expected excess distinct transcodes to return ErrTranscodeBusy")
	}
}

func TestResolveCoverPathRejectsEscapingSymlink(t *testing.T) {
	svc, bdir := setupLib(t)
	outside := filepath.Join(t.TempDir(), "secret.jpg")
	_ = os.WriteFile(outside, []byte{0xff, 0xd8, 0xff, 0xe0}, 0o644)
	link := filepath.Join(bdir, "cover.jpg")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("symlinks unsupported")
	}
	if _, err := svc.ResolveCoverPath("demo-book", "cover.jpg"); err == nil {
		t.Fatal("expected ResolveCoverPath to reject escaping symlink cover")
	}
}
