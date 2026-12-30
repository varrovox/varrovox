package discover

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const (
	maxCatalogUncompressedBytes = 96 << 20  // 96 MB safety cap for pg_catalog.csv
	maxDownloadEPUBBytes        = 512 << 20 // match API upload limit
	maxGutenbergRDFBytes        = 256 << 10 // 256 KB cap for single-book pg<id>.rdf
)

var (
	gutenbergYearsRe      = regexp.MustCompile(`,?\s*(?:active\s+|ca\.\s+|fl\.\s+|b\.\s+|d\.\s+)?\d{1,4}\??\s*(?:B\.?C\.?E?\.?|C\.?E\.?|A\.?D\.?)?\s*-\s*(?:\d{1,4}\??\s*(?:B\.?C\.?E?\.?|C\.?E\.?|A\.?D\.?)?)?`)
	gutenbergSingleYr     = regexp.MustCompile(`,?\s*(?:b\.|d\.|fl\.|ca\.)\s*\d{3,4}\??`)
	gutenbergRoleRe       = regexp.MustCompile(`\s*\[[^\]]+\]`)
	gutenbergTitleRe    = regexp.MustCompile(`(?i),?\s*\b(?:graf|gräfin|baron|baroness|comte|comtesse|viscount|marquis|marquess|duchess|duke|earl|lord|lady|sir|saint|st\.|emperor of rome|king of [a-z\s]+|queen of [a-z\s]+|prince of [a-z\s]+)\b\.?`)
	gutenbergAutoNoteRe = regexp.MustCompile(`(?i)\s*\(This is an automatically generated summary\.?\)\s*$`)
)

// ParseGutenbergCatalogCSV parses Project Gutenberg's official pg_catalog.csv stream
// into clean, searchable GutenbergEntry rows (Text items only).
func ParseGutenbergCatalogCSV(r io.Reader) ([]db.GutenbergEntry, error) {
	cr := csv.NewReader(r)
	cr.LazyQuotes = true
	cr.FieldsPerRecord = -1

	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("read csv header: %w", err)
	}
	colIdx := map[string]int{}
	for i, h := range header {
		h = strings.TrimPrefix(strings.TrimSpace(h), "\ufeff")
		colIdx[strings.ToLower(h)] = i
	}
	idCol, hasID := colIdx["text#"]
	titleCol, hasTitle := colIdx["title"]
	if !hasID || !hasTitle {
		return nil, fmt.Errorf("unexpected pg_catalog.csv header (missing Text# or Title)")
	}
	field := func(row []string, name string) string {
		i, ok := colIdx[name]
		if !ok || i >= len(row) {
			return ""
		}
		return row[i]
	}

	entries := make([]db.GutenbergEntry, 0, 1024)
	for {
		row, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// Skip only malformed CSV syntax rows; propagate stream/context/gzip errors immediately!
			var parseErr *csv.ParseError
			if errors.As(err, &parseErr) {
				continue
			}
			return nil, fmt.Errorf("read csv row: %w", err)
		}
		if idCol >= len(row) || titleCol >= len(row) {
			continue
		}
		typ := strings.TrimSpace(field(row, "type"))
		if typ != "" && !strings.EqualFold(typ, "text") {
			continue
		}
		id, err := strconv.Atoi(strings.TrimSpace(row[idCol]))
		if err != nil || id <= 0 {
			continue
		}
		title := cleanGutenbergTitle(row[titleCol])
		if title == "" || isGutenbergMetaIndexTitle(title) {
			continue
		}
		author := cleanGutenbergAuthors(field(row, "authors"))
		lang := cleanGutenbergLanguage(field(row, "language"))
		issued := strings.TrimSpace(field(row, "issued"))
		subjects := cleanGutenbergList(field(row, "subjects"))
		shelves := cleanGutenbergList(field(row, "bookshelves"))

		entries = append(entries, db.GutenbergEntry{
			GutenbergID: id,
			Title:       title,
			Author:      author,
			Language:    lang,
			Issued:      issued,
			Subjects:    subjects,
			Bookshelves: shelves,
			NormKey:     textnorm.NormalizeBookMatchKey(title, author),
			BaseNormKey: textnorm.NormalizeBaseBookMatchKey(title, author),
		})
	}
	return entries, nil
}

func isGutenbergMetaIndexTitle(title string) bool {
	low := strings.ToLower(title)
	return strings.Contains(low, "linked index of all pg") ||
		strings.Contains(low, "index of the project gutenberg") ||
		strings.Contains(low, "project gutenberg complete works") ||
		(strings.Contains(low, "project gutenberg works of") && strings.Contains(low, "index")) ||
		strings.HasPrefix(low, "index of project gutenberg")
}

func cleanGutenbergTitle(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			kept = append(kept, ln)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	joined := strings.Join(kept, ": ")
	joined = strings.ReplaceAll(joined, ";: ", "; ")
	joined = strings.ReplaceAll(joined, ":: ", ": ")
	joined = strings.ReplaceAll(joined, ".: ", ". ")
	return textnorm.CleanWhitespace(joined)
}

func cleanGutenbergAuthors(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, ";")
	var primary []string
	var fallback []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		lower := strings.ToLower(p)
		isSecondary := strings.Contains(lower, "[illustrator]") ||
			strings.Contains(lower, "[translator]") ||
			strings.Contains(lower, "[editor]") ||
			strings.Contains(lower, "[contributor]") ||
			strings.Contains(lower, "[commentator]") ||
			strings.Contains(lower, "[compiler]") ||
			strings.Contains(lower, "[adapter]")
		cleaned := formatSingleGutenbergAuthor(p)
		if cleaned == "" {
			continue
		}
		if isSecondary {
			fallback = append(fallback, cleaned)
		} else {
			primary = append(primary, cleaned)
		}
	}
	chosen := primary
	if len(chosen) == 0 {
		chosen = fallback
	}
	if len(chosen) > 2 {
		chosen = chosen[:2]
	}
	return strings.Join(chosen, ", ")
}

func formatSingleGutenbergAuthor(raw string) string {
	s := gutenbergRoleRe.ReplaceAllString(raw, "")
	s = gutenbergYearsRe.ReplaceAllString(s, "")
	s = gutenbergSingleYr.ReplaceAllString(s, "")
	s = gutenbergTitleRe.ReplaceAllString(s, "")
	s = strings.Trim(strings.TrimSpace(s), ",; ")
	if s == "" {
		return ""
	}
	// Flip "Austen, Jane" or "Tolstoy, Leo" -> "Jane Austen" / "Leo Tolstoy"
	if idx := strings.Index(s, ","); idx > 0 {
		last := strings.TrimSpace(s[:idx])
		rest := strings.Trim(strings.TrimSpace(s[idx+1:]), ", ")
		// Remove any leftover internal commas from stripped titles (e.g. "Leo, ")
		rest = strings.Trim(strings.ReplaceAll(rest, ",", " "), " ")
		if last != "" && rest != "" && len(strings.Fields(last)) <= 3 && !strings.EqualFold(rest, "Jr.") && !strings.EqualFold(rest, "Sr.") {
			s = rest + " " + last
		} else if last != "" && rest == "" {
			s = last
		}
	}
	return textnorm.CleanWhitespace(s)
}

func cleanGutenbergLanguage(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "en"
	}
	for _, sep := range []string{";", ",", " "} {
		if idx := strings.Index(s, sep); idx > 0 {
			s = s[:idx]
		}
	}
	return strings.TrimSpace(s)
}

func cleanGutenbergList(raw string) string {
	parts := strings.Split(raw, ";")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p), "Browsing:"))
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "; ")
}

type capReader struct {
	r         io.Reader
	remaining int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		var probe [1]byte
		n, err := c.r.Read(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("catalog exceeds maximum size limit (%d bytes)", maxCatalogUncompressedBytes)
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}

// SyncGutenberg downloads Project Gutenberg's official pg_catalog.csv.gz (respecting ETag)
// and atomically replaces the dedicated SQLite FTS5 catalog in CacheDir.
func (s *Service) SyncGutenberg(ctx context.Context) (int, error) {
	if s.Catalog == nil {
		return 0, fmt.Errorf("gutenberg catalog store unavailable")
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	return s.syncGutenbergLocked(ctx)
}

func (s *Service) syncGutenbergLocked(ctx context.Context) (int, error) {
	existingCount, _, existingETag, _ := s.Catalog.Info()
	schemaMismatch := s.Catalog.SchemaVersion() != db.GutenbergCatalogSchemaVersion

	u := defaultGutenbergBaseURL + "/cache/epub/feeds/pg_catalog.csv.gz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return existingCount, err
	}
	req.Header.Set("User-Agent", s.userAgent())
	if existingCount > 0 && existingETag != "" && !schemaMismatch {
		req.Header.Set("If-None-Match", existingETag)
	}

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return existingCount, fmt.Errorf("fetch gutenberg catalog: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		_ = s.Catalog.TouchSyncTime()
		return existingCount, nil
	}
	if resp.StatusCode != http.StatusOK {
		return existingCount, fmt.Errorf("gutenberg catalog HTTP %d", resp.StatusCode)
	}

	// Sniff actual gzip magic bytes (0x1f 0x8b) rather than relying on URL or headers.
	br := bufio.NewReader(resp.Body)
	var rawReader io.Reader = br
	if magic, peekErr := br.Peek(2); peekErr == nil && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return existingCount, fmt.Errorf("gunzip gutenberg catalog: %w", err)
		}
		defer gz.Close()
		rawReader = gz
	}

	capped := &capReader{r: rawReader, remaining: maxCatalogUncompressedBytes}
	entries, err := ParseGutenbergCatalogCSV(capped)
	if err != nil {
		return existingCount, err
	}
	if len(entries) == 0 {
		return existingCount, fmt.Errorf("parsed 0 entries from gutenberg catalog")
	}
	if err := s.Catalog.ReplaceCatalog(ctx, entries, resp.Header.Get("ETag")); err != nil {
		return existingCount, err
	}
	return len(entries), nil
}

type epubDownloadErr struct {
	err       error
	retryable bool
}

func (e *epubDownloadErr) Error() string { return e.err.Error() }
func (e *epubDownloadErr) Unwrap() error { return e.err }

// DownloadGutenbergEPUB downloads the best available EPUB for a Project Gutenberg ID
// into destDir, verifying ZIP magic bytes and capping file size.
func (s *Service) DownloadGutenbergEPUB(ctx context.Context, gutenbergID int, destDir string) (string, error) {
	if gutenbergID <= 0 || gutenbergID >= 10_000_000 {
		return "", fmt.Errorf("invalid Project Gutenberg book ID %d", gutenbergID)
	}
	if s.Catalog != nil {
		if count, _, _, err := s.Catalog.Info(); err == nil && count > 0 {
			entry, err := s.Catalog.GetByID(gutenbergID)
			if err != nil {
				return "", err
			}
			if entry == nil {
				return "", fmt.Errorf("Project Gutenberg book #%d not found in catalog", gutenbergID)
			}
		}
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}

	base := defaultGutenbergBaseURL
	candidates := []string{
		fmt.Sprintf("%s/cache/epub/%d/pg%d-images-3.epub", base, gutenbergID, gutenbergID),
		fmt.Sprintf("%s/cache/epub/%d/pg%d-images.epub", base, gutenbergID, gutenbergID),
		fmt.Sprintf("%s/cache/epub/%d/pg%d.epub", base, gutenbergID, gutenbergID),
	}

	var lastErr error
	for _, u := range candidates {
		path, err := s.tryDownloadEPUB(ctx, u, gutenbergID, destDir)
		if err == nil {
			return path, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var dlErr *epubDownloadErr
		if errors.As(err, &dlErr) && !dlErr.retryable {
			// Stop immediately on 429/5xx/network errors instead of hammering Gutenberg with 3x requests.
			return "", dlErr.err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no EPUB available for Project Gutenberg #%d", gutenbergID)
	}
	return "", lastErr
}

func (s *Service) tryDownloadEPUB(ctx context.Context, u string, gutenbergID int, destDir string) (string, error) {
	dlCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, u, nil)
	if err != nil {
		return "", &epubDownloadErr{err: err, retryable: false}
	}
	req.Header.Set("User-Agent", s.userAgent())

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return "", &epubDownloadErr{err: err, retryable: false}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return "", &epubDownloadErr{err: fmt.Errorf("HTTP %d from %s", resp.StatusCode, u), retryable: true}
	}
	if resp.StatusCode != http.StatusOK {
		return "", &epubDownloadErr{err: fmt.Errorf("HTTP %d from %s", resp.StatusCode, u), retryable: false}
	}

	f, err := os.CreateTemp(destDir, fmt.Sprintf("pg%d-*.epub", gutenbergID))
	if err != nil {
		return "", &epubDownloadErr{err: err, retryable: false}
	}
	dstPath := f.Name()

	limited := io.LimitReader(resp.Body, maxDownloadEPUBBytes+1)
	n, copyErr := io.Copy(f, limited)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return "", &epubDownloadErr{err: copyErr, retryable: false}
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return "", &epubDownloadErr{err: closeErr, retryable: false}
	}
	if n > maxDownloadEPUBBytes {
		_ = os.Remove(dstPath)
		return "", &epubDownloadErr{err: fmt.Errorf("downloaded EPUB exceeds size limit"), retryable: false}
	}
	if n < 64 {
		_ = os.Remove(dstPath)
		return "", &epubDownloadErr{err: fmt.Errorf("downloaded file too small to be a valid EPUB"), retryable: true}
	}

	check, err := os.Open(dstPath)
	if err != nil {
		_ = os.Remove(dstPath)
		return "", &epubDownloadErr{err: err, retryable: false}
	}
	var magic [4]byte
	_, readErr := io.ReadFull(check, magic[:])
	_ = check.Close()
	if readErr != nil || magic[0] != 'P' || magic[1] != 'K' || magic[2] != 0x03 || magic[3] != 0x04 {
		_ = os.Remove(dstPath)
		return "", &epubDownloadErr{err: fmt.Errorf("downloaded file from %s is not a valid EPUB archive", u), retryable: true}
	}
	return dstPath, nil
}

// ParseGutenbergRDFSummary extracts the editorial/marc520 book summary from a
// Project Gutenberg pg<id>.rdf XML stream (Go's encoding/xml never expands external entities).
func ParseGutenbergRDFSummary(r io.Reader) (string, error) {
	dec := xml.NewDecoder(io.LimitReader(r, maxGutenbergRDFBytes))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "marc520" {
			continue
		}
		var text string
		if err := dec.DecodeElement(&text, &se); err != nil {
			return "", err
		}
		cleaned := cleanGutenbergSummary(text)
		if cleaned != "" {
			return cleaned, nil
		}
	}
}

func cleanGutenbergSummary(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.TrimSpace(s)
	s = gutenbergAutoNoteRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	return textnorm.TruncateRunes(s, 4000)
}

func (s *Service) summariesCacheDir() string {
	base := s.Cfg.CacheDir
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "discover", "summaries")
}

// FetchGutenbergSummary fetches and caches a Project Gutenberg book's marc520 summary
// from its lightweight per-book RDF metadata file (pg<id>.rdf).
func (s *Service) FetchGutenbergSummary(ctx context.Context, gutenbergID int) (string, error) {
	if gutenbergID <= 0 || gutenbergID >= 10_000_000 {
		return "", nil
	}

	if summary, ok := s.gtSummaryCache.get(gutenbergID); ok {
		return summary, nil
	}

	// When the local Gutenberg catalog is populated, skip outbound fetches & disk writes for IDs
	// that do not exist in the catalog.
	if s.Catalog != nil {
		if cnt, _, _, err := s.Catalog.Info(); err == nil && cnt > 0 {
			if ent, gErr := s.Catalog.GetByID(gutenbergID); gErr == nil && ent == nil {
				return "", nil
			}
		}
	}

	dir := s.summariesCacheDir()
	txtPath := filepath.Join(dir, fmt.Sprintf("gt-%d.txt", gutenbergID))
	missPath := filepath.Join(dir, fmt.Sprintf("gt-%d.missing", gutenbergID))

	if raw, err := os.ReadFile(txtPath); err == nil && len(raw) > 0 {
		summary := strings.TrimSpace(string(raw))
		s.gtSummaryCache.put(gutenbergID, summary)
		return summary, nil
	}
	if st, err := os.Stat(missPath); err == nil && time.Since(st.ModTime()) < missingCoverTTL {
		s.gtSummaryCache.put(gutenbergID, "")
		return "", nil
	}

	s.summaryMu.Lock()
	if s.summaryFlights == nil {
		s.summaryFlights = map[int]*summaryFlight{}
	}
	if s.summarySem == nil {
		s.summarySem = make(chan struct{}, maxSummaryConcurrency)
	}
	if fl, ok := s.summaryFlights[gutenbergID]; ok {
		s.summaryMu.Unlock()
		select {
		case <-fl.done:
			return fl.summary, fl.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	fl := &summaryFlight{done: make(chan struct{})}
	s.summaryFlights[gutenbergID] = fl
	sem := s.summarySem
	s.summaryMu.Unlock()

	defer func() {
		s.summaryMu.Lock()
		delete(s.summaryFlights, gutenbergID)
		s.summaryMu.Unlock()
		close(fl.done)
	}()

	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		fl.err = ctx.Err()
		return "", fl.err
	}

	u := fmt.Sprintf("%s/cache/epub/%d/pg%d.rdf", defaultGutenbergBaseURL, gutenbergID, gutenbergID)
	qCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(qCtx, http.MethodGet, u, nil)
	if err != nil {
		fl.err = err
		return "", err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "application/rdf+xml, application/xml, text/xml")

	resp, err := s.httpClient().Do(req)
	if err != nil {
		fl.err = err
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(missPath, []byte("404"), 0o644)
		s.gtSummaryCache.put(gutenbergID, "")
		s.maybePruneSummaryCache(dir)
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		fl.err = fmt.Errorf("gutenberg rdf HTTP %d", resp.StatusCode)
		return "", fl.err
	}

	summary, err := ParseGutenbergRDFSummary(resp.Body)
	if err != nil {
		fl.err = err
		return "", err
	}

	_ = os.MkdirAll(dir, 0o755)
	if summary == "" {
		_ = os.WriteFile(missPath, []byte("empty"), 0o644)
		s.gtSummaryCache.put(gutenbergID, "")
		s.maybePruneSummaryCache(dir)
		return "", nil
	}

	if fsutil.AtomicWriteFile(txtPath, []byte(summary)) == nil {
		_ = os.Remove(missPath)
	}
	s.gtSummaryCache.put(gutenbergID, summary)
	s.maybePruneSummaryCache(dir)
	fl.summary = summary
	return summary, nil
}

func (s *Service) maybePruneSummaryCache(dir string) {
	s.summaryMu.Lock()
	s.summaryWritesSincePrune++
	if s.summaryWritesSincePrune < pruneWriteThreshold && time.Since(s.lastSummaryPruneTime) < coverPruneInterval {
		s.summaryMu.Unlock()
		return
	}
	s.summaryWritesSincePrune = 0
	s.lastSummaryPruneTime = time.Now()
	s.summaryMu.Unlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileInfo struct {
		path    string
		size    int64
		modTime time.Time
	}
	var kept []fileInfo
	var totalBytes int64
	now := time.Now()
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(dir, name)
		info, err := e.Info()
		if err != nil {
			continue
		}
		if strings.HasSuffix(name, ".missing") && now.Sub(info.ModTime()) >= missingCoverTTL {
			_ = os.Remove(full)
			continue
		}
		if strings.Contains(name, ".tmp-") && now.Sub(info.ModTime()) >= time.Hour {
			_ = os.Remove(full)
			continue
		}
		kept = append(kept, fileInfo{path: full, size: info.Size(), modTime: info.ModTime()})
		totalBytes += info.Size()
	}
	if len(kept) <= maxSummaryCacheFiles && totalBytes <= maxSummaryCacheBytes {
		return
	}
	sort.Slice(kept, func(i, j int) bool {
		return kept[i].modTime.Before(kept[j].modTime)
	})
	for len(kept) > maxSummaryCacheFiles || totalBytes > maxSummaryCacheBytes {
		victim := kept[0]
		kept = kept[1:]
		totalBytes -= victim.size
		_ = os.Remove(victim.path)
	}
}
