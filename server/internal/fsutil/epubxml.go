package fsutil

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	xmlVer11Re   = regexp.MustCompile(`(?i)\bversion\s*=\s*["']1\.1["']`)
	xmlEncAttrRe = regexp.MustCompile(`(?i)\bencoding\s*=\s*["'][^"']+["']`)
)

var cp1252Extra = [32]rune{
	0x20AC, 0xFFFD, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0xFFFD, 0x017D, 0xFFFD,
	0xFFFD, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0xFFFD, 0x017E, 0x0178,
}

func DecodeCP1252Byte(b byte) rune {
	if b >= 0x80 && b <= 0x9F {
		return cp1252Extra[b-0x80]
	}
	return rune(b)
}

type singleByteUTF8Reader struct {
	src     io.Reader
	mapByte func(byte) rune
	inBuf   [1024]byte
	outBuf  []byte
}

func NewSingleByteUTF8Reader(src io.Reader, mapByte func(byte) rune) io.Reader {
	return &singleByteUTF8Reader{src: src, mapByte: mapByte}
}

func (r *singleByteUTF8Reader) Read(p []byte) (int, error) {
	if len(r.outBuf) == 0 {
		n, err := r.src.Read(r.inBuf[:])
		if n > 0 {
			r.outBuf = r.outBuf[:0]
			var enc [utf8.UTFMax]byte
			for i := 0; i < n; i++ {
				rn := r.mapByte(r.inBuf[i])
				w := utf8.EncodeRune(enc[:], rn)
				r.outBuf = append(r.outBuf, enc[:w]...)
			}
		}
		if len(r.outBuf) == 0 {
			return 0, err
		}
	}
	copied := copy(p, r.outBuf)
	r.outBuf = r.outBuf[copied:]
	return copied, nil
}

func DecodeUTF16Bytes(raw []byte, littleEndian bool) []byte {
	if len(raw)%2 == 1 {
		raw = raw[:len(raw)-1]
	}
	u16 := make([]uint16, len(raw)/2)
	for i := 0; i < len(u16); i++ {
		if littleEndian {
			u16[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
		} else {
			u16[i] = uint16(raw[2*i])<<8 | uint16(raw[2*i+1])
		}
	}
	return []byte(string(utf16.Decode(u16)))
}

func decodeLatin1SmartByte(b byte) rune {
	// Many older EPUBs declare iso-8859-1 while containing Windows-1252 smart quotes in 0x80..0x9F.
	if b >= 0x80 && b <= 0x9F {
		if rn := cp1252Extra[b-0x80]; rn != 0xFFFD {
			return rn
		}
	}
	return rune(b)
}

func XMLCharsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8", "us-ascii", "ascii", "ansi_x3.4-1968":
		return input, nil
	case "iso-8859-1", "iso8859-1", "iso_8859-1", "latin1", "latin-1", "l1":
		return NewSingleByteUTF8Reader(input, decodeLatin1SmartByte), nil
	case "windows-1252", "cp1252", "win-1252", "x-cp1252":
		return NewSingleByteUTF8Reader(input, DecodeCP1252Byte), nil
	case "iso-8859-15", "iso8859-15", "latin9", "latin-9":
		return NewSingleByteUTF8Reader(input, func(b byte) rune {
			switch b {
			case 0xA4:
				return 0x20AC
			case 0xA6:
				return 0x0160
			case 0xA8:
				return 0x0161
			case 0xB4:
				return 0x017D
			case 0xB8:
				return 0x017E
			case 0xBC:
				return 0x0152
			case 0xBD:
				return 0x0153
			case 0xBE:
				return 0x0178
			default:
				return rune(b)
			}
		}), nil
	case "utf-16", "utf-16le", "utf-16be":
		data, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		hasBOM := len(data) >= 2 && ((data[0] == 0xFE && data[1] == 0xFF) || (data[0] == 0xFF && data[1] == 0xFE))
		if !hasBOM && bytes.IndexByte(data, 0) < 0 && utf8.Valid(data) {
			return bytes.NewReader(data), nil
		}
		le := strings.ToLower(strings.TrimSpace(charset)) != "utf-16be"
		if len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF {
			le = false
			data = data[2:]
		} else if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
			le = true
			data = data[2:]
		}
		return bytes.NewReader(DecodeUTF16Bytes(data, le)), nil
	default:
		// Fallback to Latin-1/CP1252 so unusual legacy encodings still parse metadata safely.
		return NewSingleByteUTF8Reader(input, decodeLatin1SmartByte), nil
	}
}

func NormalizeXMLProlog(raw []byte) []byte {
	// Convert UTF-16 with BOM upfront and strip encoding attribute so xml.Decoder reads UTF-8.
	convertedUTF16 := false
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		raw = DecodeUTF16Bytes(raw[2:], true)
		convertedUTF16 = true
	} else if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		raw = DecodeUTF16Bytes(raw[2:], false)
		convertedUTF16 = true
	} else {
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	}
	trimmed := bytes.TrimLeft(raw, " \t\r\n")
	if !bytes.HasPrefix(trimmed, []byte("<?xml")) {
		return raw
	}
	limit := len(trimmed)
	if limit > 256 {
		limit = 256
	}
	endIdx := bytes.Index(trimmed[:limit], []byte("?>"))
	if endIdx < 0 {
		return raw
	}
	decl := trimmed[:endIdx+2]
	rest := trimmed[endIdx+2:]
	fixedDecl := xmlVer11Re.ReplaceAll(decl, []byte(`version="1.0"`))
	if convertedUTF16 {
		fixedDecl = xmlEncAttrRe.ReplaceAll(fixedDecl, []byte(`encoding="utf-8"`))
	}
	if bytes.Equal(fixedDecl, decl) && len(trimmed) == len(raw) {
		return raw
	}
	out := make([]byte, 0, len(fixedDecl)+len(rest))
	out = append(out, fixedDecl...)
	out = append(out, rest...)
	return out
}

func NewLenientXMLDecoder(raw []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(NormalizeXMLProlog(raw)))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = XMLCharsetReader
	return dec
}

func ParseContainerOPFPath(containerXML []byte) string {
	dec := NewLenientXMLDecoder(containerXML)
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "rootfile" {
			continue
		}
		var fullPath, mediaType string
		for _, attr := range se.Attr {
			switch attr.Name.Local {
			case "full-path":
				fullPath = strings.TrimSpace(attr.Value)
			case "media-type":
				mediaType = strings.TrimSpace(attr.Value)
			}
		}
		if fullPath != "" && (mediaType == "" || mediaType == "application/oebps-package+xml") {
			return fullPath
		}
	}
}
