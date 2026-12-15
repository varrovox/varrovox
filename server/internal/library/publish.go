package library

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var unsafePublishCharsRe = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)

// SafePublishName mirrors varrovox/package.py's safe_name() so Go and Python compute
// identical, traversal-safe directory and file names.
func SafePublishName(s string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(s), ": ", " - ")
	cleaned = unsafePublishCharsRe.ReplaceAllString(cleaned, "-")
	cleaned = strings.Trim(cleaned, " .")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "book"
	}
	return cleaned
}

// FastFingerprintFile computes the same v1 fast fingerprint (size + first/last 64KB SHA-256)
// used by the external library scanner so published_exports and scanner records match cleanly.
func FastFingerprintFile(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := st.Size()
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "v1:%d:", size)
	const sampleBytes = 64 * 1024
	if size <= sampleBytes*2 {
		if _, err := io.Copy(h, f); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	buf := make([]byte, sampleBytes)
	if n, err := io.ReadFull(f, buf); err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	} else {
		_, _ = h.Write(buf[:n])
	}
	if _, err := f.Seek(size-sampleBytes, io.SeekStart); err != nil {
		return "", err
	}
	if n, err := io.ReadFull(f, buf); err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	} else {
		_, _ = h.Write(buf[:n])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ProbeDirWritable checks whether dir exists and allows creating/removing a temp file.
func ProbeDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".varrovox-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func pathStrictlyInsideDir(rootRes, targetRes string) bool {
	rel, err := filepath.Rel(rootRes, targetRes)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func pathAtOrInsideDir(rootRes, targetRes string) bool {
	rel, err := filepath.Rel(rootRes, targetRes)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// ActiveM4BPublishDir resolves the active external destination for generated M4B files:
//  1. Enabled non-ebooks library_roots row with publish_target = 1 AND currently writable
//  2. Configured ExportM4BDir (if set & writable/creatable)
//  3. Empty string (local-only books/<slug>/out/m4b/)
func (s *Service) ActiveM4BPublishDir() (dir string, label string, ok bool) {
	if s.DB != nil {
		if roots, err := s.DB.ListLibraryRoots(); err == nil {
			for _, r := range roots {
				if !r.Enabled || !r.PublishTarget || r.Kind == "ebooks" || strings.TrimSpace(r.Path) == "" {
					continue
				}
				resolved, err := filepath.EvalSymlinks(r.Path)
				if err != nil {
					continue
				}
				if ProbeDirWritable(resolved) {
					return resolved, r.Name, true
				}
			}
		}
	}
	if strings.TrimSpace(s.ExportM4BDir) != "" {
		if err := os.MkdirAll(s.ExportM4BDir, 0o755); err == nil {
			if resolved, err := filepath.EvalSymlinks(s.ExportM4BDir); err == nil && ProbeDirWritable(resolved) {
				return resolved, "Export M4B Dir", true
			}
		}
	}
	return "", "", false
}

// HasActiveM4BPublishDir reports whether an external writable M4B publish destination is configured.
func (s *Service) HasActiveM4BPublishDir() bool {
	_, _, ok := s.ActiveM4BPublishDir()
	return ok
}

// IsAutoPublishM4BEnabled checks the persisted admin setting (app_settings) with envDefault fallback.
func (s *Service) IsAutoPublishM4BEnabled(envDefault bool) bool {
	if s.DB != nil {
		if val, found, err := s.DB.GetAppSetting("auto_publish_m4b"); err == nil && found {
			v := strings.ToLower(strings.TrimSpace(val))
			return v == "true" || v == "1" || v == "yes" || v == "on"
		}
	}
	return envDefault
}

// ActiveM4BPublishDirCached resolves the active M4B publish destination for read-only status
// responses (e.g. GET /api/libraries) using cached DB writability without writing probe files on disk.
func (s *Service) ActiveM4BPublishDirCached() (dir string, label string, ok bool) {
	if s.DB != nil {
		if roots, err := s.DB.ListLibraryRoots(); err == nil {
			for _, r := range roots {
				if !r.Enabled || !r.PublishTarget || !r.Writable || r.Kind == "ebooks" || strings.TrimSpace(r.Path) == "" {
					continue
				}
				resolved, err := filepath.EvalSymlinks(r.Path)
				if err != nil {
					continue
				}
				if st, sErr := os.Stat(resolved); sErr == nil && st.IsDir() {
					return resolved, r.Name, true
				}
			}
		}
	}
	if strings.TrimSpace(s.ExportM4BDir) != "" {
		if resolved, err := filepath.EvalSymlinks(s.ExportM4BDir); err == nil {
			if st, sErr := os.Stat(resolved); sErr == nil && st.IsDir() {
				return resolved, "Export M4B Dir", true
			}
		} else {
			return filepath.Clean(s.ExportM4BDir), "Export M4B Dir", true
		}
	}
	return "", "", false
}

// PublishRootForPath returns the matching enabled library root (or ExportM4BDir) that strictly
// contains absPath, or empty string if unmatched.
func (s *Service) PublishRootForPath(absPath string) string {
	if strings.TrimSpace(absPath) == "" {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return ""
	}
	if s.DB != nil {
		if roots, err := s.DB.ListLibraryRoots(); err == nil {
			for _, r := range roots {
				if !r.Enabled || r.Kind == "ebooks" || strings.TrimSpace(r.Path) == "" {
					continue
				}
				rootRes, err := filepath.EvalSymlinks(r.Path)
				if err != nil {
					continue
				}
				if pathStrictlyInsideDir(rootRes, resolved) {
					return rootRes
				}
			}
		}
	}
	if strings.TrimSpace(s.ExportM4BDir) != "" {
		if expRes, err := filepath.EvalSymlinks(s.ExportM4BDir); err == nil && pathStrictlyInsideDir(expRes, resolved) {
			return expRes
		}
	}
	return ""
}

// IsPathInsidePublishDir verifies that absPath resolves to a regular file strictly inside either
// an enabled non-ebooks library root or the configured ExportM4BDir.
func (s *Service) IsPathInsidePublishDir(absPath string) bool {
	if strings.TrimSpace(absPath) == "" {
		return false
	}
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return false
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	return s.PublishRootForPath(resolved) != ""
}

// ResolveM4BExportPath returns the active M4B artifact path for a book, preferring a valid
// published_exports target inside an allowed publish directory and falling back to books/<slug>/out/m4b/.
func (s *Service) ResolveM4BExportPath(slug string) (m4bPath string, published bool, stale bool) {
	if s.DB != nil {
		if pub, err := s.DB.GetPublishedExport(slug, "m4b"); err == nil && pub != nil && pub.DestPath != "" {
			if s.IsPathInsidePublishDir(pub.DestPath) {
				return pub.DestPath, true, pub.Stale
			}
		}
	}
	if dir, err := s.BookDir(slug); err == nil {
		if local := findFirstFile(filepath.Join(dir, "out", "m4b"), ".m4b"); local != "" {
			return local, false, false
		}
	}
	return "", false, false
}

func friendlyVoiceLabel(voice string) string {
	v := strings.TrimSpace(voice)
	if v == "" {
		return "Varrovox"
	}
	// Kokoro voice blends use `,` and `=` (e.g. "bm_george=60,am_onyx=40") or `+`/`*`.
	rawParts := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '+' })
	var names []string
	seen := map[string]bool{}
	for _, part := range rawParts {
		part = strings.TrimSpace(part)
		if idx := strings.IndexAny(part, "=*:"); idx > 0 {
			part = strings.TrimSpace(part[:idx])
		}
		if len(part) > 3 && part[2] == '_' {
			part = part[3:]
		}
		part = SafePublishName(part)
		if part == "" || part == "book" {
			continue
		}
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		label := string(runes)
		if !seen[label] {
			seen[label] = true
			names = append(names, label)
		}
		if len(names) == 2 {
			break
		}
	}
	if len(names) == 0 {
		return "Varrovox"
	}
	return "Varrovox - " + strings.Join(names, " + ")
}

// SameFileOrPath reports whether a and b refer to the exact same path or underlying file
// (handling case-insensitive APFS/SMB volumes cleanly).
func SameFileOrPath(a, b string) bool {
	ca, cb := filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	if stA, errA := os.Stat(ca); errA == nil {
		if stB, errB := os.Stat(cb); errB == nil && os.SameFile(stA, stB) {
			return true
		}
	}
	return false
}

// ensureNearestExistingParentInside checks that the deepest existing ancestor of candidatePath
// resolves (via EvalSymlinks) to a directory inside rootRes, preventing symlink escape during writes.
func ensureNearestExistingParentInside(rootRes, candidatePath string) error {
	cur := filepath.Dir(candidatePath)
	for {
		if st, err := os.Lstat(cur); err == nil {
			if !st.IsDir() && (st.Mode()&os.ModeSymlink == 0) {
				return fmt.Errorf("publish parent %q is not a directory", cur)
			}
			res, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return fmt.Errorf("resolve publish parent %q: %w", cur, err)
			}
			if resSt, sErr := os.Stat(res); sErr != nil || !resSt.IsDir() {
				return fmt.Errorf("publish parent %q does not resolve to a directory", cur)
			}
			if !pathAtOrInsideDir(rootRes, res) {
				return fmt.Errorf("publish path %q escapes publish root", candidatePath)
			}
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("publish path %q has no existing ancestor inside root", candidatePath)
		}
		cur = parent
	}
}

// ResolveM4BPublishDest computes a non-clobbering destination `.m4b` path inside the active
// publish directory. Returns ("", "", nil) when no writable publish target is configured (meaning
// package.py should write locally to books/<slug>/out/m4b/).
//
// `probeSlugTag` inspects an existing `.m4b` file and returns its `varrovox_slug` metadata tag
// (empty string if not a Varrovox M4B).
func (s *Service) ResolveM4BPublishDest(slug string, probeSlugTag func(path string) (string, error)) (destPath string, publishDir string, err error) {
	publishDir, _, ok := s.ActiveM4BPublishDir()
	if !ok {
		return "", "", nil
	}

	var author, title, voice, series string
	var seriesIdx float64
	var year int
	if dir, bErr := s.BookDir(slug); bErr == nil {
		if cfg, cErr := readBookToml(filepath.Join(dir, "book.toml")); cErr == nil {
			author = cfg.Author
			title = cfg.Title
			year = cfg.Year
			voice = cfg.Voice
			series = cfg.Series
			seriesIdx = cfg.SeriesIndex
		}
	}
	if s.DB != nil {
		if row, gErr := s.DB.GetBook(slug); gErr == nil && row != nil {
			if title == "" {
				title = row.Title
			}
			if author == "" {
				author = row.Author
			}
			if year == 0 {
				year = row.Year
			}
			if voice == "" {
				voice = row.Voice
			}
			if series == "" {
				series = row.Series
				seriesIdx = row.SeriesIndex
			}
		}
	}
	if strings.TrimSpace(author) == "" {
		author = "Unknown Author"
	}
	if strings.TrimSpace(title) == "" {
		title = slug
	}

	safeAuthor := SafePublishName(author)
	safeTitle := SafePublishName(title)
	bookFolder := safeTitle
	if year > 0 {
		bookFolder = SafePublishName(fmt.Sprintf("%s (%d)", title, year))
	}
	targetDir := filepath.Join(publishDir, safeAuthor, bookFolder)
	if strings.TrimSpace(series) != "" {
		safeSeries := SafePublishName(series)
		if seriesIdx > 0 {
			if seriesIdx == float64(int(seriesIdx)) {
				bookFolder = SafePublishName(fmt.Sprintf("%02d - %s", int(seriesIdx), bookFolder))
			} else {
				bookFolder = SafePublishName(fmt.Sprintf("%g - %s", seriesIdx, bookFolder))
			}
		}
		targetDir = filepath.Join(publishDir, safeAuthor, safeSeries, bookFolder)
	}

	var prevPubDest, prevPubFP string
	if s.DB != nil {
		if pub, pErr := s.DB.GetPublishedExport(slug, "m4b"); pErr == nil && pub != nil {
			prevPubDest = filepath.Clean(pub.DestPath)
			prevPubFP = pub.FastFingerprint
		}
	}

	canUseCandidate := func(candidate string) (bool, error) {
		if err := ensureNearestExistingParentInside(publishDir, candidate); err != nil {
			return false, err
		}
		st, lErr := os.Lstat(candidate)
		if os.IsNotExist(lErr) {
			return true, nil
		}
		if lErr != nil {
			return false, lErr
		}
		// Never overwrite a directory or a symlink!
		if st.IsDir() || (st.Mode()&os.ModeSymlink != 0) {
			return false, nil
		}
		// Check embedded varrovox_slug provenance tag first.
		if probeSlugTag != nil {
			if tagSlug, pErr := probeSlugTag(candidate); pErr == nil && strings.TrimSpace(tagSlug) != "" {
				return strings.TrimSpace(tagSlug) == slug, nil
			}
		}
		// Fallback when no tag was found (e.g. mocked worker or legacy M4B): only replace if
		// published_exports points to this exact file AND its on-disk fingerprint is untouched.
		if prevPubDest != "" && SameFileOrPath(candidate, prevPubDest) && prevPubFP != "" {
			if curFP, fErr := FastFingerprintFile(candidate); fErr == nil && curFP == prevPubFP {
				return true, nil
			}
		}
		return false, nil
	}

	baseCandidate := filepath.Join(targetDir, safeTitle+".m4b")
	if allowed, cErr := canUseCandidate(baseCandidate); cErr != nil {
		return "", "", cErr
	} else if allowed {
		return baseCandidate, publishDir, nil
	}

	// Disambiguate cleanly so we NEVER clobber a human/unrelated audiobook!
	suffix := friendlyVoiceLabel(voice)
	for n := 1; n <= 99; n++ {
		name := fmt.Sprintf("%s (%s).m4b", safeTitle, suffix)
		if n > 1 {
			name = fmt.Sprintf("%s (%s %d).m4b", safeTitle, suffix, n)
		}
		cand := filepath.Join(targetDir, name)
		if allowed, cErr := canUseCandidate(cand); cErr != nil {
			return "", "", cErr
		} else if allowed {
			return cand, publishDir, nil
		}
	}
	return "", "", fmt.Errorf("could not allocate non-clobbering M4B publish path in %s", targetDir)
}
