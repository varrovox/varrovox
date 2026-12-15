package scanner

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
)

// DedupeSummary reports external books auto-hidden or auto-restored against managed books.
type DedupeSummary struct {
	AutoHidden   int `json:"auto_hidden"`
	AutoRestored int `json:"auto_restored"`
}

func fileSHA256Hex(filePath string) (string, error) {
	f, err := os.Open(filePath)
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

func managedAudioDuplicateMatch(m, ext db.BookRow) bool {
	if m.Origin != "managed" || m.Hidden || m.Missing {
		return false
	}
	if m.AudioSource != "imported" || !m.HasAlignment {
		return false
	}
	score, _, _ := ScoreBookPair(m, ext)
	if score < 0.72 {
		return false
	}
	if m.TotalDurationMS > 0 && ext.TotalDurationMS > 0 {
		maxDur := m.TotalDurationMS
		if ext.TotalDurationMS > maxDur {
			maxDur = ext.TotalDurationMS
		}
		diff := m.TotalDurationMS - ext.TotalDurationMS
		if diff < 0 {
			diff = -diff
		}
		// Allow up to 15% difference because aligned chapter timelines omit opening/closing credits.
		return float64(diff)/float64(maxDur) <= 0.15
	}
	return score >= 0.90
}

// DedupeExternalAgainstManaged auto-hides external duplicates of pre-existing managed books:
//  1. External EPUBs whose full SHA-256 matches a managed book's original.epub.
//  2. External audiobooks matching an already-aligned managed imported audiobook (same work + duration within 15%).
//
// Auto-hidden duplicates stay non-destructively visible under Hidden (dedup_state="auto_hidden")
// and automatically restore if their managed counterpart is later deleted. Books manually restored
// by an admin (dedup_state="user_kept") or carrying user progress/annotations are never auto-hidden.
func (s *Service) DedupeExternalAgainstManaged() DedupeSummary {
	s.matchMu.Lock()
	defer s.matchMu.Unlock()

	var summary DedupeSummary
	if s.DB == nil {
		return summary
	}

	visible, err := s.DB.ListBooks()
	if err != nil {
		return summary
	}
	hidden, err := s.DB.ListHiddenBooks()
	if err != nil {
		return summary
	}

	managedBySHA := map[string][]db.BookRow{}
	managedEPUBSizes := map[int64]bool{}
	managedByPartialMD5 := map[string]bool{}
	var managedImportedAudio []db.BookRow

	for _, b := range visible {
		if b.Origin != "managed" || b.Hidden || b.Missing {
			continue
		}
		if b.HasEPUB {
			sha := b.EpubSHA256
			if s.BooksDir != "" {
				origPath := filepath.Join(s.BooksDir, b.Slug, "original.epub")
				if st, stErr := os.Stat(origPath); stErr == nil && st.Mode().IsRegular() {
					managedEPUBSizes[st.Size()] = true
					if sha == "" {
						if computed, hErr := fileSHA256Hex(origPath); hErr == nil && computed != "" {
							sha = computed
							b.EpubSHA256 = computed
							_ = s.DB.SetBookEpubSHA256(b.Slug, computed)
						}
					}
				}
			}
			if sha != "" {
				managedBySHA[sha] = append(managedBySHA[sha], b)
			}
			if b.EpubPartialMD5 != "" {
				managedByPartialMD5[b.EpubPartialMD5] = true
			}
		}
		if b.AudioSource == "imported" && b.HasAlignment {
			managedImportedAudio = append(managedImportedAudio, b)
		}
	}

	resolveExternalEPUBSHA := func(ext db.BookRow) string {
		if ext.EpubSHA256 != "" {
			return ext.EpubSHA256
		}
		if len(managedBySHA) == 0 {
			return ""
		}
		src, srcErr := s.DB.GetBookSource(ext.Slug, "epub")
		if srcErr != nil || src == nil || src.Missing || src.SourcePath == "" || !library.IsEPUBExt(src.SourcePath) {
			return ""
		}
		// Fast prefilter: only hash files whose size or KOReader partial MD5 matches a managed book
		// (or when managed EPUB sizes couldn't be stat'd from BooksDir, e.g. DB-only tests).
		shouldHash := len(managedEPUBSizes) == 0
		if !shouldHash && src.SizeBytes > 0 && managedEPUBSizes[src.SizeBytes] {
			shouldHash = true
		}
		if !shouldHash && ext.EpubPartialMD5 != "" && managedByPartialMD5[ext.EpubPartialMD5] {
			shouldHash = true
		}
		if !shouldHash {
			return ""
		}
		sha, hErr := fileSHA256Hex(src.SourcePath)
		if hErr != nil || sha == "" {
			return ""
		}
		_ = s.DB.SetBookEpubSHA256(ext.Slug, sha)
		return sha
	}

	matchesAnyManaged := func(ext db.BookRow) bool {
		if ext.Origin != "external" || ext.Missing {
			return false
		}
		switch {
		case ext.HasEPUB && !ext.HasExternalAudio:
			sha := resolveExternalEPUBSHA(ext)
			return sha != "" && len(managedBySHA[sha]) > 0
		case !ext.HasEPUB && ext.HasExternalAudio:
			for _, m := range managedImportedAudio {
				if managedAudioDuplicateMatch(m, ext) {
					return true
				}
			}
			return false
		case ext.HasEPUB && ext.HasExternalAudio:
			// Paired external book: only hide if BOTH its EPUB hash AND its audio match the same managed book.
			sha := resolveExternalEPUBSHA(ext)
			if sha == "" {
				return false
			}
			for _, m := range managedBySHA[sha] {
				if managedAudioDuplicateMatch(m, ext) {
					return true
				}
			}
			return false
		default:
			return false
		}
	}

	// Pass A: Auto-hide newly discovered or existing external duplicates of managed books.
	if len(managedBySHA) > 0 || len(managedImportedAudio) > 0 {
		for _, ext := range visible {
			if ext.Origin != "external" || ext.Missing || ext.Hidden || ext.DedupState == "user_kept" {
				continue
			}
			// Never auto-hide an external EPUB that already has rendered TTS chapters or alignment.
			if ext.HasEPUB && (ext.HasAlignment || ext.RenderedChapters > 0) {
				continue
			}
			if !matchesAnyManaged(ext) {
				continue
			}
			if hasData, uErr := s.DB.BookHasUserData(ext.Slug); uErr != nil || hasData {
				continue
			}
			if changed, hErr := s.DB.SetBookAutoHiddenDuplicate(ext.Slug, true); hErr == nil && changed {
				summary.AutoHidden++
			}
		}
	}

	// Pass B: Auto-restore previously auto-hidden duplicates if their managed counterpart was removed.
	for _, hb := range hidden {
		if hb.Origin != "external" || hb.DedupState != "auto_hidden" || hb.Missing {
			continue
		}
		if !matchesAnyManaged(hb) {
			if changed, rErr := s.DB.SetBookAutoHiddenDuplicate(hb.Slug, false); rErr == nil && changed {
				summary.AutoRestored++
			}
		}
	}

	if summary.AutoHidden > 0 || summary.AutoRestored > 0 {
		_ = s.DB.PruneStalePendingMatchSuggestions()
		s.publishEvent("library_updated", map[string]string{"slug": "*"})
		log.Printf("[dedup] auto-hidden %d external duplicate(s), auto-restored %d book(s)", summary.AutoHidden, summary.AutoRestored)
	}
	return summary
}
