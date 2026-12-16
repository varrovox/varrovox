package library

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
)

type Service struct {
	BooksDir     string
	LexiconsDir  string
	CacheDir     string
	ExportM4BDir string
	DB           *db.DB

	segMu    sync.Mutex
	segLocks map[string]*sync.Mutex
}

type BookConfig = model.BookConfig
type BookConfigPatch = model.BookConfigPatch
type PauseConfig = model.PauseConfig
type ChapterConfig = model.ChapterConfig
type AlignmentTrack = model.AlignmentTrack
type AlignmentClip = model.AlignmentClip
type AlignmentFile = model.AlignmentFile
type AlignmentChapter = model.AlignmentChapter
type AlignmentSegment = model.AlignmentSegment
type SpineSegRange = model.SpineSegRange
type ChapterStatus = model.ChapterStatus
type BookDetail = model.BookDetail
type LexiconEntry = model.LexiconEntry
type LexiconDoc = model.LexiconDoc
type SharedLexiconSummary = model.SharedLexiconSummary
type ScriptSentence = model.ScriptSentence
type ChapterScriptView = model.ChapterScriptView
type SentencePatch = model.SentencePatch

var (
	segIDPrefixRe  = regexp.MustCompile(`^\[([A-Za-z]\d+-[A-Za-z]\d+(?:,[A-Za-z]\d+-[A-Za-z]\d+)*)\](?:\s+|$)`)
	segIDBracketRe = regexp.MustCompile(`(?m)^(?:#+\s*|>\s*)?\[([^\]]+)\]`)
	segIDItemRe    = regexp.MustCompile(`p(\d+)-s(\d+)`)
	inlineLinkRe   = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	htmlCommentRe  = regexp.MustCompile(`(?s)<!--.*?-->`)
)

func (s *Service) BookDir(slug string) (string, error) {
	if err := fsutil.ValidateSlug(slug); err != nil {
		return "", err
	}
	return filepath.Join(s.BooksDir, slug), nil
}

func (s *Service) FindExportPaths(slug string) (m4bPath, readaloudPath, mp3Dir string, err error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return "", "", "", err
	}
	m4bPath, _, _ = s.ResolveM4BExportPath(slug)
	readaloudPath = findFirstFile(filepath.Join(dir, "out", "readaloud"), ".epub")
	if firstMP3 := findFirstFile(filepath.Join(dir, "out", "mp3"), ".mp3"); firstMP3 != "" {
		mp3Dir = filepath.Dir(firstMP3)
	}
	return m4bPath, readaloudPath, mp3Dir, nil
}

func (s *Service) DeleteBook(slug string) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	// External books NEVER have their source media deleted from disk: live ones are hidden and
	// sidecar-cleaned; already-missing ones have only their dead DB state and sidecar dir purged.
	if s.DB != nil {
		if existing, err := s.DB.GetBook(slug); err == nil && existing != nil && existing.Origin == "external" {
			if _, statErr := os.Stat(dir); statErr == nil {
				if err := os.RemoveAll(dir); err != nil {
					return fmt.Errorf("remove sidecar directory: %w", err)
				}
			}
			if existing.Missing {
				return s.DB.DeleteBookData(slug)
			}
			return s.DB.SetBookHidden(slug, true)
		}
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return s.DB.DeleteBookData(slug)
		}
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove book directory: %w", err)
	}
	return s.DB.DeleteBookData(slug)
}

func normalizeAudioSource(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "imported", "paired":
		return "imported"
	default:
		return "tts"
	}
}

func findFirstFile(dir, ext string) string {
	var found string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ext) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func wavDurationMS(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	var hdr [12]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return 0
	}

	var byteRate uint32
	var dataSize uint32
	for i := 0; i < 32; i++ {
		var chunkHdr [8]byte
		if _, err := io.ReadFull(f, chunkHdr[:]); err != nil {
			break
		}
		id := string(chunkHdr[0:4])
		size := binary.LittleEndian.Uint32(chunkHdr[4:8])
		switch id {
		case "fmt ":
			pad := int64(size % 2)
			if size >= 16 {
				var fmtBuf [16]byte
				if _, err := io.ReadFull(f, fmtBuf[:]); err != nil {
					return 0
				}
				byteRate = binary.LittleEndian.Uint32(fmtBuf[8:12])
				if rem := int64(size-16) + pad; rem > 0 {
					if _, err := f.Seek(rem, io.SeekCurrent); err != nil {
						return 0
					}
				}
			} else if _, err := f.Seek(int64(size)+pad, io.SeekCurrent); err != nil {
				return 0
			}
		case "data":
			dataSize = size
			if byteRate > 0 {
				return int64(dataSize) * 1000 / int64(byteRate)
			}
			skip := int64(size) + int64(size%2)
			if _, err := f.Seek(skip, io.SeekCurrent); err != nil {
				return 0
			}
		default:
			skip := int64(size)
			if skip%2 == 1 {
				skip++
			}
			if _, err := f.Seek(skip, io.SeekCurrent); err != nil {
				return 0
			}
		}
		if byteRate > 0 && dataSize > 0 {
			return int64(dataSize) * 1000 / int64(byteRate)
		}
	}
	return 0
}
