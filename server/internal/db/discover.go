package db

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const MaxPendingRequestsPerUser = 50

var ErrTooManyPendingRequests = errors.New("too many pending book requests")

type GutenbergEntry struct {
	GutenbergID int    `json:"gutenberg_id"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	Language    string `json:"language"`
	Issued      string `json:"issued"`
	Subjects    string `json:"subjects"`
	Bookshelves string `json:"bookshelves"`
	NormKey     string `json:"-"`
	BaseNormKey string `json:"-"`
}

type BookRequestRow struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	UserName    string `json:"user_name"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	Year        int    `json:"year"`
	ISBN        string `json:"isbn"`
	OLWorkID    string `json:"ol_work_id"`
	GutenbergID int    `json:"gutenberg_id"`
	CoverURL    string `json:"cover_url"`
	Note        string `json:"note"`
	Status      string `json:"status"` // "pending" | "fulfilled" | "dismissed"
	BookSlug    string `json:"book_slug"`
	NormKey     string `json:"-"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

var (
	parenSuffixRe   = regexp.MustCompile(`\s*[\(\[][^\)\]]*[\)\]]\s*$`)
	yearRangeRe     = regexp.MustCompile(`\b\d{3,4}\??\s*-\s*\d{0,4}\??\b`)
	authorRoleRe    = regexp.MustCompile(`\[[^\]]*\]`)
	multiSpaceRe    = regexp.MustCompile(`\s+`)
	leadingArtRe    = regexp.MustCompile(`^(the|a|an)\s+`)
	validOLWorkRe   = regexp.MustCompile(`^OL[0-9]{1,12}W$`)
	authorSuffixSet = map[string]bool{
		"jr": true, "sr": true, "ii": true, "iii": true, "iv": true,
		"phd": true, "md": true, "esq": true, "sir": true, "dr": true,
	}
)

// ParseOLWorkID validates and normalizes an Open Library work key (e.g. "/works/OL66554W" -> "OL66554W").
func ParseOLWorkID(raw string) string {
	k := strings.TrimSpace(raw)
	k = strings.TrimPrefix(k, "/works/")
	k = strings.TrimPrefix(k, "works/")
	if !validOLWorkRe.MatchString(k) {
		return ""
	}
	return k
}

// TruncateRunes trims s to at most maxRunes UTF-8 runes without splitting multibyte characters.
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

// foldLatinRune folds common accented Latin letters to base ASCII equivalents so
// "Les Misérables" matches "Les Miserables" and "Brontë" matches "Bronte".
func foldLatinRune(r rune) string {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'ā', 'ă', 'ą':
		return "a"
	case 'æ':
		return "ae"
	case 'ç', 'ć', 'ĉ', 'ċ', 'č':
		return "c"
	case 'ď', 'đ', 'ð':
		return "d"
	case 'è', 'é', 'ê', 'ë', 'ē', 'ĕ', 'ė', 'ę', 'ě':
		return "e"
	case 'ĝ', 'ğ', 'ġ', 'ģ':
		return "g"
	case 'ĥ', 'ħ':
		return "h"
	case 'ì', 'í', 'î', 'ï', 'ĩ', 'ī', 'ĭ', 'į', 'ı':
		return "i"
	case 'ĵ':
		return "j"
	case 'ķ':
		return "k"
	case 'ĺ', 'ļ', 'ľ', 'ŀ', 'ł':
		return "l"
	case 'ñ', 'ń', 'ņ', 'ň':
		return "n"
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø', 'ō', 'ŏ', 'ő':
		return "o"
	case 'œ':
		return "oe"
	case 'ŕ', 'ŗ', 'ř':
		return "r"
	case 'ś', 'ŝ', 'ş', 'š':
		return "s"
	case 'ß':
		return "ss"
	case 'ţ', 'ť', 'ŧ', 'þ':
		return "t"
	case 'ù', 'ú', 'û', 'ü', 'ũ', 'ū', 'ŭ', 'ů', 'ű', 'ų':
		return "u"
	case 'ŵ':
		return "w"
	case 'ý', 'ÿ', 'ŷ':
		return "y"
	case 'ź', 'ż', 'ž':
		return "z"
	default:
		return string(r)
	}
}

// NormalizeISBN strips dashes and spaces, keeping only ASCII digits and trailing X.
func NormalizeISBN(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) != 10 && len(s) != 13 {
		return ""
	}
	return s
}

func normalizeTitleCore(s string) string {
	s = parenSuffixRe.ReplaceAllString(s, "")
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteString(foldLatinRune(r))
		} else if r == '\'' || r == '\u2019' {
			// Drop apostrophes ("alice's" -> "alices")
		} else {
			b.WriteRune(' ')
		}
	}
	out := strings.TrimSpace(multiSpaceRe.ReplaceAllString(b.String(), " "))
	out = leadingArtRe.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}

// NormalizeTitle preserves subtitles so distinct series volumes (e.g.
// "The Lord of the Rings: The Two Towers" vs "...: The Return of the King")
// never collapse into the same key.
func NormalizeTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return normalizeTitleCore(s)
}

// NormalizeBaseTitle strips subtitles after ":" / ";" / " — " / " - " for secondary
// classic-edition matching (e.g. "Frankenstein; Or, The Modern Prometheus" <-> "Frankenstein").
func NormalizeBaseTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "\r\n"); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	for _, sep := range []string{":", ";", " — ", " – ", " - "} {
		if idx := strings.Index(s, sep); idx >= 3 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	return normalizeTitleCore(s)
}

// NormalizeAuthorSurname extracts a lowercase diacritic-folded primary surname across
// "First Last", "Last, First", and "First Last, Second Author" formats.
func NormalizeAuthorSurname(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, ";"); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = authorRoleRe.ReplaceAllString(s, "")
	s = yearRangeRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	// When a comma is present ("Austen, Jane", "Shelley, Mary Wollstonecraft",
	// "George R. R. Martin, Gardner Dozois", "John Smith, Jr."), the primary author's
	// surname is consistently the last non-suffix word before the first comma.
	segment := s
	if comma := strings.Index(s, ","); comma > 0 {
		segment = strings.TrimSpace(s[:comma])
	}
	words := strings.Fields(segment)
	for i := len(words) - 1; i >= 0; i-- {
		w := cleanAlphaNum(words[i])
		if w == "" || authorSuffixSet[w] {
			continue
		}
		return w
	}
	return ""
}

func cleanAlphaNum(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteString(foldLatinRune(r))
		}
	}
	return b.String()
}

// NormalizeBookMatchKey builds a full-title deduplication key from title + primary author surname.
func NormalizeBookMatchKey(title, author string) string {
	nt := NormalizeTitle(title)
	if nt == "" {
		return ""
	}
	na := NormalizeAuthorSurname(author)
	if na == "" {
		return nt
	}
	return nt + "|" + na
}

// NormalizeBaseBookMatchKey builds a subtitle-stripped key for matching Gutenberg classic editions.
func NormalizeBaseBookMatchKey(title, author string) string {
	nt := NormalizeBaseTitle(title)
	if nt == "" {
		return ""
	}
	na := NormalizeAuthorSurname(author)
	if na == "" {
		return nt
	}
	return nt + "|" + na
}

// Book Requests

func (d *DB) CreateOrGetBookRequest(r BookRequestRow) (*BookRequestRow, bool, error) {
	r.UserID = normUserID(r.UserID)
	r.Title = TruncateRunes(strings.TrimSpace(r.Title), 300)
	r.Author = TruncateRunes(strings.TrimSpace(r.Author), 200)
	r.ISBN = NormalizeISBN(r.ISBN)
	r.OLWorkID = ParseOLWorkID(r.OLWorkID)
	r.Note = TruncateRunes(strings.TrimSpace(r.Note), 280)
	if r.GutenbergID < 0 || r.GutenbergID >= 10_000_000 {
		r.GutenbergID = 0
	}
	if r.Year < 0 || r.Year > 2200 {
		r.Year = 0
	}
	r.NormKey = NormalizeBookMatchKey(r.Title, r.Author)
	if r.Status == "" {
		r.Status = "pending"
	}
	now := nowUTC()
	if r.CreatedAt == "" {
		r.CreatedAt = now
	}
	r.UpdatedAt = now

	tx, err := d.sql.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	// Check if this user already has a pending request for the same book inside the tx
	row := tx.QueryRow(`
		SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		FROM book_requests
		WHERE user_id = ? AND status = 'pending' AND (
			(? != '' AND ol_work_id = ?) OR
			(? > 0 AND gutenberg_id = ?) OR
			(? != '' AND norm_key = ?)
		)
		LIMIT 1
	`, r.UserID, r.OLWorkID, r.OLWorkID, r.GutenbergID, r.GutenbergID, r.NormKey, r.NormKey)
	if existing, scanErr := scanBookRequest(row); scanErr == nil {
		if r.Note != "" && r.Note != existing.Note {
			if _, err := tx.Exec(`UPDATE book_requests SET note = ?, updated_at = ? WHERE id = ?`, r.Note, now, existing.ID); err != nil {
				return nil, false, err
			}
			existing.Note = r.Note
			existing.UpdatedAt = now
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		return &existing, false, nil
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, false, scanErr
	}

	// Enforce per-user pending request cap
	var pendingCount int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM book_requests WHERE user_id = ? AND status = 'pending'`, r.UserID).Scan(&pendingCount); err != nil {
		return nil, false, err
	}
	if pendingCount >= MaxPendingRequestsPerUser {
		return nil, false, fmt.Errorf("%w (limit %d)", ErrTooManyPendingRequests, MaxPendingRequestsPerUser)
	}

	if _, err := tx.Exec(`
		INSERT INTO book_requests (
			id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, r.ID, r.UserID, r.UserName, r.Title, r.Author, r.Year, r.ISBN, r.OLWorkID,
		r.GutenbergID, r.CoverURL, r.Note, r.Status, r.BookSlug, r.NormKey, r.CreatedAt, r.UpdatedAt); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &r, true, nil
}

func scanBookRequest(scanner interface{ Scan(...any) error }) (BookRequestRow, error) {
	var r BookRequestRow
	err := scanner.Scan(
		&r.ID, &r.UserID, &r.UserName, &r.Title, &r.Author, &r.Year, &r.ISBN, &r.OLWorkID,
		&r.GutenbergID, &r.CoverURL, &r.Note, &r.Status, &r.BookSlug, &r.NormKey, &r.CreatedAt, &r.UpdatedAt,
	)
	return r, err
}

func (d *DB) GetBookRequest(id string) (*BookRequestRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		FROM book_requests WHERE id = ?
	`, id)
	r, err := scanBookRequest(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (d *DB) ListBookRequests(userID string, isAdmin bool) ([]BookRequestRow, error) {
	var rows *sql.Rows
	var err error
	if isAdmin {
		rows, err = d.sql.Query(`
			SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
				gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
			FROM book_requests
			ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'fulfilled' THEN 1 ELSE 2 END ASC, created_at DESC
			LIMIT 200
		`)
	} else {
		rows, err = d.sql.Query(`
			SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
				gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
			FROM book_requests
			WHERE user_id = ?
			ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'fulfilled' THEN 1 ELSE 2 END ASC, created_at DESC
			LIMIT 100
		`, normUserID(userID))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookRequestRow{}
	for rows.Next() {
		r, err := scanBookRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) ListPendingBookRequests() ([]BookRequestRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		FROM book_requests
		WHERE status = 'pending'
		ORDER BY created_at DESC
		LIMIT 500
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookRequestRow{}
	for rows.Next() {
		r, err := scanBookRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) CountPendingBookRequests() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM book_requests WHERE status = 'pending'`).Scan(&n)
	return n, err
}

func (d *DB) UpdateBookRequestStatus(id, status, bookSlug string) (*BookRequestRow, error) {
	switch status {
	case "pending", "fulfilled", "dismissed":
	default:
		return nil, fmt.Errorf("invalid request status %q", status)
	}
	now := nowUTC()
	var res sql.Result
	var err error
	if status == "fulfilled" {
		res, err = d.sql.Exec(`
			UPDATE book_requests SET status = ?, book_slug = CASE WHEN ? != '' THEN ? ELSE book_slug END, updated_at = ?
			WHERE id = ?
		`, status, bookSlug, bookSlug, now, id)
	} else {
		// Clear stale book_slug when returning to pending or dismissing
		res, err = d.sql.Exec(`
			UPDATE book_requests SET status = ?, book_slug = '', updated_at = ?
			WHERE id = ?
		`, status, now, id)
	}
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, nil
	}
	return d.GetBookRequest(id)
}

func (d *DB) DeleteBookRequest(id, userID string, isAdmin bool) (bool, error) {
	var res sql.Result
	var err error
	if isAdmin {
		res, err = d.sql.Exec(`DELETE FROM book_requests WHERE id = ?`, id)
	} else {
		res, err = d.sql.Exec(`DELETE FROM book_requests WHERE id = ? AND user_id = ?`, id, normUserID(userID))
	}
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func userTagsAllowBook(role string, allowedTags, bookTags []string) bool {
	if role == "admin" || len(allowedTags) == 0 {
		return true
	}
	allowed := map[string]bool{}
	for _, t := range allowedTags {
		if norm := strings.ToLower(strings.TrimSpace(t)); norm != "" {
			allowed[norm] = true
		}
	}
	if len(allowed) == 0 {
		return true
	}
	for _, bt := range bookTags {
		if allowed[strings.ToLower(strings.TrimSpace(bt))] {
			return true
		}
	}
	return false
}

// FulfillMatchingBookRequests marks pending requests fulfilled when a matching book is
// accessible to the requesting user, returning the deduplicated list of affected user IDs.
func (d *DB) FulfillMatchingBookRequests(slug, title, author, isbn string, bookTags []string, gutenbergID int, explicitRequestID string) ([]string, error) {
	if slug == "" {
		return nil, nil
	}
	normKey := NormalizeBookMatchKey(title, author)
	normTitle := NormalizeTitle(title)
	if len(normTitle) < 6 {
		// Avoid false-positive authorless fulfillment on short/generic titles like "It" or "Home"
		normTitle = ""
	}
	normISBN := NormalizeISBN(isbn)
	if explicitRequestID == "" && gutenbergID <= 0 && normKey == "" && normISBN == "" && normTitle == "" {
		return nil, nil
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
		SELECT r.id, r.user_id, COALESCE(u.role, 'reader'), COALESCE(u.allowed_tags_json, '[]')
		FROM book_requests r
		LEFT JOIN users u ON u.id = r.user_id
		WHERE r.status = 'pending' AND (
			(? != '' AND r.id = ?) OR
			(? > 0 AND r.gutenberg_id = ?) OR
			(? != '' AND r.norm_key = ?) OR
			(? != '' AND r.isbn = ?) OR
			(? != '' AND r.author = '' AND r.norm_key = ?)
		)
	`, explicitRequestID, explicitRequestID, gutenbergID, gutenbergID, normKey, normKey, normISBN, normISBN, normTitle, normTitle)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		id     string
		userID string
	}
	var toFulfill []candidate
	for rows.Next() {
		var id, uid, role, tagsRaw string
		if err := rows.Scan(&id, &uid, &role, &tagsRaw); err != nil {
			rows.Close()
			return nil, err
		}
		allowed := decodeTags(tagsRaw)
		if !userTagsAllowBook(role, allowed, bookTags) {
			// Do not leak a restricted book's slug or give the reader a 403 link before the book is tagged for their shelf.
			continue
		}
		toFulfill = append(toFulfill, candidate{id: id, userID: uid})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(toFulfill) == 0 {
		return nil, nil
	}

	now := nowUTC()
	seenUsers := map[string]bool{}
	affectedUsers := make([]string, 0, len(toFulfill))
	for _, c := range toFulfill {
		if _, err := tx.Exec(`
			UPDATE book_requests SET status = 'fulfilled', book_slug = ?, updated_at = ?
			WHERE id = ? AND status = 'pending'
		`, slug, now, c.id); err != nil {
			return nil, err
		}
		if !seenUsers[c.userID] {
			seenUsers[c.userID] = true
			affectedUsers = append(affectedUsers, c.userID)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return affectedUsers, nil
}
