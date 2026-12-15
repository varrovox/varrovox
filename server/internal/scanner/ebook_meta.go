package scanner

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/varrovox/varrovox/server/internal/library"
)

// ErrDRMProtected indicates a DRM-encrypted ebook that Varrovox refuses to index or decrypt.
var ErrDRMProtected = errors.New("DRM-protected ebook")

// Windows-1251 (0x80..0xFF) Unicode codepoints for Cyrillic FictionBook 2 files.
var cp1251High = [128]rune{
	0x0402, 0x0403, 0x201A, 0x0453, 0x201E, 0x2026, 0x2020, 0x2021,
	0x20AC, 0x2030, 0x0409, 0x2039, 0x040A, 0x040C, 0x040B, 0x040F,
	0x0452, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0xFFFD, 0x2122, 0x0459, 0x203A, 0x045A, 0x045C, 0x045B, 0x045F,
	0x00A0, 0x040E, 0x045E, 0x0408, 0x00A4, 0x0490, 0x00A6, 0x00A7,
	0x0401, 0x00A9, 0x0404, 0x00AB, 0x00AC, 0x00AD, 0x00AE, 0x0407,
	0x00B0, 0x00B1, 0x0406, 0x0456, 0x0491, 0x00B5, 0x00B6, 0x00B7,
	0x0451, 0x2116, 0x0454, 0x00BB, 0x0458, 0x0405, 0x0455, 0x0457,
	0x0410, 0x0411, 0x0412, 0x0413, 0x0414, 0x0415, 0x0416, 0x0417,
	0x0418, 0x0419, 0x041A, 0x041B, 0x041C, 0x041D, 0x041E, 0x041F,
	0x0420, 0x0421, 0x0422, 0x0423, 0x0424, 0x0425, 0x0426, 0x0427,
	0x0428, 0x0429, 0x042A, 0x042B, 0x042C, 0x042D, 0x042E, 0x042F,
	0x0430, 0x0431, 0x0432, 0x0433, 0x0434, 0x0435, 0x0436, 0x0437,
	0x0438, 0x0439, 0x043A, 0x043B, 0x043C, 0x043D, 0x043E, 0x043F,
	0x0440, 0x0441, 0x0442, 0x0443, 0x0444, 0x0445, 0x0446, 0x0447,
	0x0448, 0x0449, 0x044A, 0x044B, 0x044C, 0x044D, 0x044E, 0x044F,
}

// KOI8-R (0x80..0xFF) Unicode codepoints for legacy Russian FB2 files.
var koi8rHigh = [128]rune{
	0x2500, 0x2502, 0x250C, 0x2510, 0x2514, 0x2518, 0x251C, 0x2524,
	0x252C, 0x2534, 0x253C, 0x2580, 0x2584, 0x2588, 0x258C, 0x2590,
	0x2591, 0x2592, 0x2593, 0x2320, 0x25A0, 0x2219, 0x221A, 0x2248,
	0x2264, 0x2265, 0x00A0, 0x2321, 0x00B0, 0x00B2, 0x00B7, 0x00F7,
	0x2550, 0x2551, 0x2552, 0x0451, 0x2553, 0x2554, 0x2555, 0x2556,
	0x2557, 0x2558, 0x2559, 0x255A, 0x255B, 0x255C, 0x255D, 0x255E,
	0x255F, 0x2560, 0x2561, 0x0401, 0x2562, 0x2563, 0x2564, 0x2565,
	0x2566, 0x2567, 0x2568, 0x2569, 0x256A, 0x256B, 0x256C, 0x00A9,
	0x044E, 0x0430, 0x0431, 0x0446, 0x0434, 0x0435, 0x0444, 0x0433,
	0x0445, 0x0438, 0x0439, 0x043A, 0x043B, 0x043C, 0x043D, 0x043E,
	0x043F, 0x044F, 0x0440, 0x0441, 0x0442, 0x0443, 0x0436, 0x0432,
	0x044C, 0x044B, 0x0437, 0x0448, 0x044D, 0x0449, 0x0447, 0x044A,
	0x042E, 0x0410, 0x0411, 0x0426, 0x0414, 0x0415, 0x0424, 0x0413,
	0x0425, 0x0418, 0x0419, 0x041A, 0x041B, 0x041C, 0x041D, 0x041E,
	0x041F, 0x042F, 0x0420, 0x0421, 0x0422, 0x0423, 0x0416, 0x0412,
	0x042C, 0x042B, 0x0417, 0x0428, 0x042D, 0x0429, 0x0427, 0x042A,
}

// ParseEbookMetadata parses metadata from any supported external ebook format
// (.epub, .azw3, .kf8, .mobi, .fb2) using pure Go with zero external dependencies.
func ParseEbookMetadata(ebookPath string) (*EPUBMeta, error) {
	ext := strings.ToLower(filepath.Ext(ebookPath))
	switch ext {
	case ".epub":
		return ParseEPUBMetadata(ebookPath)
	case ".azw3", ".kf8", ".mobi":
		return ParseMOBIMetadata(ebookPath)
	case ".fb2":
		return ParseFB2Metadata(ebookPath)
	default:
		return nil, fmt.Errorf("unsupported external ebook format %q", ext)
	}
}

// IsMOBIDRMProtected performs an O(1) PalmDOC header check to see if a .mobi/.azw3/.kf8 file has DRM.
func IsMOBIDRMProtected(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".azw3" && ext != ".kf8" && ext != ".mobi" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [86]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return false
	}
	ident := string(hdr[60:68])
	if ident != "BOOKMOBI" && ident != "TEXtREAd" {
		return false
	}
	if binary.BigEndian.Uint16(hdr[76:78]) == 0 {
		return false
	}
	rec0Off := int64(binary.BigEndian.Uint32(hdr[78:82]))
	var rec0Head [16]byte
	if _, err := f.ReadAt(rec0Head[:], rec0Off); err != nil {
		return false
	}
	return binary.BigEndian.Uint16(rec0Head[12:14]) != 0
}

// CacheEbookCover caches a downscaled JPEG/WebP cover thumbnail from a Calibre sidecar cover,
// EPUB zip cover href, or raw embedded cover bytes (MOBI/AZW3/FB2).
func CacheEbookCover(cacheDir, rootPath, fingerprint, ebookPath, coverZipHref string, coverBytes []byte, sidecarDir string) string {
	if library.IsEPUBExt(ebookPath) {
		return CacheEPUBCover(cacheDir, rootPath, fingerprint, ebookPath, coverZipHref, sidecarDir)
	}
	if cacheDir == "" || fingerprint == "" {
		return ""
	}
	coversDir := filepath.Join(cacheDir, "covers")
	sidecarFile := ""
	if sidecarDir != "" {
		for _, cand := range []string{"cover.jpg", "cover.jpeg", "cover.png", "cover.webp"} {
			p := filepath.Join(sidecarDir, cand)
			if ok, _ := IsPathInsideDir(rootPath, p); ok {
				sidecarFile = p
				break
			}
		}
	}
	shortFP := coverCacheShortKey(fingerprint, sidecarFile)
	if tok := existingCachedCoverToken(coversDir, shortFP); tok != "" {
		return tok
	}

	var imgBytes []byte
	var rawExt string
	if sidecarFile != "" {
		if b, err := os.ReadFile(sidecarFile); err == nil && len(b) > 0 && len(b) <= 16<<20 {
			imgBytes = b
			rawExt = strings.ToLower(filepath.Ext(sidecarFile))
		}
	}
	if len(imgBytes) == 0 && len(coverBytes) > 0 && len(coverBytes) <= 16<<20 {
		imgBytes = coverBytes
	}
	if len(imgBytes) == 0 {
		return ""
	}
	return writeCoverThumbnail(coversDir, shortFP, imgBytes, rawExt)
}

// ---------------------------------------------------------------------------
// Pure-Go MOBI / AZW3 / KF8 PalmDB + MOBI + EXTH header parser
// ---------------------------------------------------------------------------

func decodeMOBIString(b []byte, encoding uint32) string {
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return ""
	}
	if encoding == 1252 {
		var sb strings.Builder
		sb.Grow(len(b))
		for _, c := range b {
			if c >= 0x80 && c <= 0x9F {
				sb.WriteRune(cp1252Extra[c-0x80])
			} else {
				sb.WriteRune(rune(c))
			}
		}
		return cleanWhitespace(sb.String())
	}
	return cleanWhitespace(string(b))
}

func readPalmRecord(f *os.File, fileSize int64, offsets []uint32, idx uint64, maxBytes int64) ([]byte, error) {
	if idx >= uint64(len(offsets)) {
		return nil, fmt.Errorf("record index %d out of range", idx)
	}
	start := int64(offsets[idx])
	end := fileSize
	if idx+1 < uint64(len(offsets)) {
		nextOff := int64(offsets[idx+1])
		if nextOff > start {
			end = nextOff
		}
	}
	if end > fileSize {
		end = fileSize
	}
	if start < 0 || start >= fileSize || end <= start {
		return nil, fmt.Errorf("invalid record %d bounds", idx)
	}
	n := end - start
	if maxBytes > 0 && n > maxBytes {
		n = maxBytes
	}
	buf := make([]byte, n)
	nr, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:nr], nil
}

// ParseMOBIMetadata parses PalmDB + PalmDOC + MOBI + EXTH headers from a .mobi/.azw3/.kf8 file.
// Returns ErrDRMProtected when the PalmDOC encryption_type field is non-zero.
func ParseMOBIMetadata(path string) (*EPUBMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := st.Size()
	if fileSize < 78 {
		return nil, fmt.Errorf("MOBI file too short")
	}

	var hdr [78]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return nil, err
	}
	ident := string(hdr[60:68])
	if ident != "BOOKMOBI" && ident != "TEXtREAd" {
		return nil, fmt.Errorf("not a valid MOBI/AZW3 file (header %q)", ident)
	}
	numRecs := int(binary.BigEndian.Uint16(hdr[76:78]))
	if numRecs <= 0 || numRecs > 200000 {
		return nil, fmt.Errorf("invalid MOBI record count %d", numRecs)
	}

	tableBytes := make([]byte, numRecs*8)
	if _, err := io.ReadFull(f, tableBytes); err != nil {
		return nil, err
	}
	offsets := make([]uint32, numRecs)
	for i := 0; i < numRecs; i++ {
		offsets[i] = binary.BigEndian.Uint32(tableBytes[i*8 : i*8+4])
	}

	rec0, err := readPalmRecord(f, fileSize, offsets, 0, 2<<20)
	if err != nil || len(rec0) < 16 {
		return nil, fmt.Errorf("truncated MOBI record 0")
	}
	encryption := binary.BigEndian.Uint16(rec0[12:14])
	if encryption != 0 {
		return nil, fmt.Errorf("%w (MOBI encryption type %d)", ErrDRMProtected, encryption)
	}

	dbName := cleanWhitespace(strings.ReplaceAll(string(bytes.TrimRight(hdr[0:32], "\x00")), "_", " "))
	meta := &EPUBMeta{
		Title:    dbName,
		Language: "en",
	}

	// Parse MOBI header (starts at offset 16 inside record 0; minimal header is >= 92 bytes total)
	rec0Len := uint64(len(rec0))
	if rec0Len >= 92 && string(rec0[16:20]) == "MOBI" {
		headerLen := uint64(binary.BigEndian.Uint32(rec0[20:24]))
		encoding := binary.BigEndian.Uint32(rec0[28:32])
		fullNameOff := uint64(binary.BigEndian.Uint32(rec0[84:88]))
		fullNameLen := uint64(binary.BigEndian.Uint32(rec0[88:92]))
		if fullNameOff > 0 && fullNameLen > 0 && fullNameOff <= rec0Len && fullNameLen <= rec0Len-fullNameOff {
			if fn := decodeMOBIString(rec0[fullNameOff:fullNameOff+fullNameLen], encoding); fn != "" {
				meta.Title = fn
			}
		}

		hasFirstImg := false
		var firstImgIdx uint64
		if rec0Len >= 112 {
			v := binary.BigEndian.Uint32(rec0[108:112])
			if v != 0xFFFFFFFF {
				hasFirstImg = true
				firstImgIdx = uint64(v)
			}
		}
		exthFlags := uint32(0)
		if rec0Len >= 132 {
			exthFlags = binary.BigEndian.Uint32(rec0[128:132])
		}

		hasCoverOff := false
		var coverOffset uint64
		hasThumbOff := false
		var thumbOffset uint64
		var authors []string
		var subjects []string
		var identifiers []string

		// Safe uint64 subtraction checks avoid 32-bit signed integer overflow on crafted headers
		if (exthFlags&0x40) != 0 && headerLen >= 16 && headerLen <= rec0Len-16 {
			exthPos := 16 + headerLen
			if exthPos <= rec0Len-12 && string(rec0[exthPos:exthPos+4]) == "EXTH" {
				exthCount := binary.BigEndian.Uint32(rec0[exthPos+8 : exthPos+12])
				if exthCount > 4096 {
					exthCount = 4096
				}
				pos := exthPos + 12
				for i := uint32(0); i < exthCount && pos <= rec0Len-8; i++ {
					rType := binary.BigEndian.Uint32(rec0[pos : pos+4])
					rLen := uint64(binary.BigEndian.Uint32(rec0[pos+4 : pos+8]))
					if rLen < 8 || rLen > rec0Len-pos {
						break
					}
					payload := rec0[pos+8 : pos+rLen]
					pos += rLen

					switch rType {
					case 100: // Author
						if s := decodeMOBIString(payload, encoding); s != "" {
							authors = appendUnique(authors, s)
						}
					case 103: // Description
						if s := stripHTMLToText(decodeMOBIString(payload, encoding)); s != "" && meta.Description == "" {
							meta.Description = s
						}
					case 104: // ISBN
						if s := decodeMOBIString(payload, encoding); s != "" {
							identifiers = appendUnique(identifiers, s)
						}
					case 105: // Subject
						if s := decodeMOBIString(payload, encoding); s != "" {
							subjects = append(subjects, s)
						}
					case 106: // Publishing date
						if meta.Year == 0 {
							if m := year4Re.FindStringSubmatch(decodeMOBIString(payload, encoding)); len(m) == 2 {
								if y, err := strconv.Atoi(m[1]); err == nil && y >= 1000 && y <= 2100 {
									meta.Year = y
								}
							}
						}
					case 113: // ASIN
						if s := decodeMOBIString(payload, encoding); s != "" {
							identifiers = appendUnique(identifiers, "asin:"+s)
						}
					case 201: // Cover offset (4-byte uint32)
						if len(payload) == 4 {
							v := binary.BigEndian.Uint32(payload)
							if v != 0xFFFFFFFF {
								hasCoverOff = true
								coverOffset = uint64(v)
							}
						}
					case 202: // Thumbnail offset (4-byte uint32)
						if len(payload) == 4 {
							v := binary.BigEndian.Uint32(payload)
							if v != 0xFFFFFFFF {
								hasThumbOff = true
								thumbOffset = uint64(v)
							}
						}
					case 503: // Updated title
						if s := decodeMOBIString(payload, encoding); s != "" {
							meta.Title = s
						}
					case 524: // Language
						if s := decodeMOBIString(payload, encoding); s != "" {
							meta.Language = s
						}
					}
				}
			}
		}

		if len(authors) > 0 {
			meta.Author = strings.Join(authors, ", ")
		}
		meta.Genre = pickCleanGenre(subjects)
		meta.Identifiers = identifiers
		meta.ISBN = extractISBN(identifiers)

		if hasFirstImg && (hasCoverOff || hasThumbOff) {
			imgOff := thumbOffset
			if hasCoverOff {
				imgOff = coverOffset
			}
			targetIdx := firstImgIdx + imgOff
			if targetIdx >= firstImgIdx { // overflow guard
				if rawImg, err := readPalmRecord(f, fileSize, offsets, targetIdx, 8<<20); err == nil && len(rawImg) > 16 {
					meta.CoverBytes = rawImg
				}
			}
		}
	}

	if strings.TrimSpace(meta.Title) == "" {
		meta.Title = cleanWhitespace(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	}
	return meta, nil
}

// ---------------------------------------------------------------------------
// Pure-Go FictionBook 2 (.fb2) metadata + cover parser
// ---------------------------------------------------------------------------

func fb2CharsetReader(charset string, input io.Reader) (io.Reader, error) {
	low := strings.ToLower(strings.TrimSpace(charset))
	switch low {
	case "windows-1251", "cp1251", "win-1251":
		return &singleByteUTF8Reader{src: input, mapByte: func(b byte) rune {
			if b < 0x80 {
				return rune(b)
			}
			return cp1251High[b-0x80]
		}}, nil
	case "koi8-r", "koi8r":
		return &singleByteUTF8Reader{src: input, mapByte: func(b byte) rune {
			if b < 0x80 {
				return rune(b)
			}
			return koi8rHigh[b-0x80]
		}}, nil
	default:
		return xmlCharsetReader(charset, input)
	}
}

// ParseFB2Metadata parses <description><title-info>, <publish-info><isbn>, and embedded cover <binary> from an .fb2 file.
func ParseFB2Metadata(path string) (*EPUBMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, 32<<20))
	if err != nil {
		return nil, err
	}

	dec := newLenientXMLDecoder(raw)
	dec.CharsetReader = fb2CharsetReader

	meta := &EPUBMeta{Language: "en"}
	var authors []string
	var subjects []string
	var identifiers []string
	var coverID string

	inTitleInfo := false
	titleInfoDone := false
	inPublishInfo := false
	inAuthor := false
	inAnnotation := false
	inCoverpage := false
	var firstName, middleName, lastName, nickName string
	var descParts []string
	var curTag string
	var textBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if meta.Title != "" {
				break
			}
			return nil, fmt.Errorf("parse FB2 XML: %w", err)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			// Skip tokenizing megabytes of <body> prose when no cover <binary> is needed
			if name == "body" && titleInfoDone && coverID == "" {
				goto done
			}
			if name == "title-info" {
				inTitleInfo = true
				continue
			}
			if name == "publish-info" {
				inPublishInfo = true
				continue
			}
			if name == "binary" && coverID != "" && len(meta.CoverBytes) == 0 {
				var bid string
				for _, a := range t.Attr {
					if strings.EqualFold(a.Name.Local, "id") {
						bid = strings.TrimSpace(a.Value)
					}
				}
				if bid == coverID {
					var b64 string
					if err := dec.DecodeElement(&b64, &t); err == nil {
						cleaned := strings.Map(func(r rune) rune {
							if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
								return -1
							}
							return r
						}, b64)
						if pad := (-len(cleaned)) & 3; pad > 0 {
							cleaned += strings.Repeat("=", pad)
						}
						if decoded, dErr := base64.StdEncoding.DecodeString(cleaned); dErr == nil && len(decoded) > 16 {
							meta.CoverBytes = decoded
						}
					}
					if titleInfoDone {
						goto done
					}
					continue
				}
			}
			if inPublishInfo && name == "isbn" {
				curTag = "isbn"
				textBuf.Reset()
				continue
			}
			if !inTitleInfo {
				continue
			}
			switch name {
			case "author":
				inAuthor = true
				firstName, middleName, lastName, nickName = "", "", "", ""
			case "annotation":
				inAnnotation = true
			case "coverpage":
				inCoverpage = true
			case "image":
				if inCoverpage && coverID == "" {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "href") {
							coverID = strings.TrimPrefix(strings.TrimSpace(a.Value), "#")
						}
					}
				}
			case "sequence":
				if meta.Series == "" {
					for _, a := range t.Attr {
						switch strings.ToLower(a.Name.Local) {
						case "name":
							meta.Series = cleanWhitespace(a.Value)
						case "number":
							if v, err := strconv.ParseFloat(strings.TrimSpace(a.Value), 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
								meta.SeriesIndex = v
							}
						}
					}
				}
			case "date":
				if meta.Year == 0 {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "value") {
							if m := year4Re.FindStringSubmatch(a.Value); len(m) == 2 {
								if y, err := strconv.Atoi(m[1]); err == nil && y >= 1000 && y <= 2100 {
									meta.Year = y
								}
							}
						}
					}
				}
				curTag = name
				textBuf.Reset()
			default:
				curTag = name
				textBuf.Reset()
			}

		case xml.CharData:
			if inAnnotation {
				if val := cleanWhitespace(string(t)); val != "" {
					descParts = append(descParts, val)
				}
				continue
			}
			if (inTitleInfo || inPublishInfo) && curTag != "" {
				textBuf.Write(t)
			}

		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if curTag == name {
				val := cleanWhitespace(textBuf.String())
				textBuf.Reset()
				if val != "" {
					if inPublishInfo && name == "isbn" {
						identifiers = appendUnique(identifiers, val)
					} else if inTitleInfo {
						if inAuthor {
							switch name {
							case "first-name":
								firstName = val
							case "middle-name":
								middleName = val
							case "last-name":
								lastName = val
							case "nickname":
								nickName = val
							}
						} else {
							switch name {
							case "book-title":
								if meta.Title == "" {
									meta.Title = val
								}
							case "genre":
								subjects = append(subjects, strings.ReplaceAll(val, "_", " "))
							case "lang":
								meta.Language = val
							case "date":
								if meta.Year == 0 {
									if m := year4Re.FindStringSubmatch(val); len(m) == 2 {
										if y, err := strconv.Atoi(m[1]); err == nil && y >= 1000 && y <= 2100 {
											meta.Year = y
										}
									}
								}
							}
						}
					}
				}
				curTag = ""
			}
			switch name {
			case "title-info":
				inTitleInfo = false
				titleInfoDone = true
			case "publish-info":
				inPublishInfo = false
			case "author":
				if inAuthor {
					var parts []string
					for _, p := range []string{firstName, middleName, lastName} {
						if p != "" {
							parts = append(parts, p)
						}
					}
					if len(parts) == 0 && nickName != "" {
						parts = append(parts, nickName)
					}
					if len(parts) > 0 {
						authors = appendUnique(authors, strings.Join(parts, " "))
					}
					inAuthor = false
				}
			case "annotation":
				inAnnotation = false
			case "coverpage":
				inCoverpage = false
			}
		}
	}

done:
	if len(authors) > 0 {
		meta.Author = strings.Join(authors, ", ")
	}
	if len(descParts) > 0 {
		meta.Description = cleanWhitespace(strings.Join(descParts, " "))
	}
	meta.Genre = pickCleanGenre(subjects)
	meta.Identifiers = identifiers
	meta.ISBN = extractISBN(identifiers)
	if strings.TrimSpace(meta.Title) == "" {
		meta.Title = cleanWhitespace(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	}
	return meta, nil
}
