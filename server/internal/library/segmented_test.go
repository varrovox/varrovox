package library

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
