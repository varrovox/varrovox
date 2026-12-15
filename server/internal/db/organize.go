package db

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

type SeriesRow struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	SortName    string `json:"sort_name"`
	NormKey     string `json:"norm_key,omitempty"`
	Description string `json:"description"`
	CoverPath   string `json:"cover_path"`
	AutoCreated bool   `json:"auto_created"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type BookSeriesLink struct {
	BookSlug      string  `json:"book_slug"`
	SeriesID      string  `json:"series_id"`
	SeriesSlug    string  `json:"series_slug"`
	SeriesName    string  `json:"series_name"`
	Sequence      float64 `json:"sequence"`
	SequenceLabel string  `json:"sequence_label,omitempty"`
	IsPrimary     bool    `json:"is_primary"`
	Source        string  `json:"source,omitempty"`
}

type BookSeriesInput struct {
	SeriesName    string  `json:"series_name"`
	SeriesSlug    string  `json:"series_slug,omitempty"`
	Sequence      float64 `json:"sequence"`
	SequenceLabel string  `json:"sequence_label,omitempty"`
	IsPrimary     bool    `json:"is_primary"`
}

type SeriesBookOrderEntry struct {
	BookSlug      string  `json:"book_slug"`
	Sequence      float64 `json:"sequence"`
	SequenceLabel string  `json:"sequence_label,omitempty"`
	Year          *int    `json:"year,omitempty"`
}

type CollectionRow struct {
	ID              string `json:"id"`
	Slug            string `json:"slug"`
	Name            string `json:"name"`
	SortName        string `json:"sort_name"`
	Description     string `json:"description"`
	CoverPath       string `json:"cover_path"`
	Kind            string `json:"kind"` // "manual" | "universe" | "catalog"
	CollapseOnShelf bool   `json:"collapse_on_shelf"`
	OwnerUserID     string `json:"owner_user_id"` // "" = shared
	AutoCreated     bool   `json:"auto_created"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

type CollectionItemRow struct {
	CollectionID string `json:"collection_id"`
	ItemType     string `json:"item_type"` // "book" | "series"
	ItemID       string `json:"item_id"`   // book_slug or series_id
	Position     int    `json:"position"`
	AddedAt      string `json:"added_at"`
}

type AuthorRow struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	SortName  string `json:"sort_name"`
	NormKey   string `json:"norm_key,omitempty"`
	Bio       string `json:"bio"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type BookAuthorLink struct {
	BookSlug   string `json:"book_slug"`
	AuthorID   string `json:"author_id"`
	AuthorSlug string `json:"author_slug"`
	AuthorName string `json:"author_name"`
	Role       string `json:"role"` // "author" | "translator" | "editor"
	Position   int    `json:"position"`
}

type ParsedAuthor struct {
	Name string
	Role string // "author" | "translator" | "editor"
}

type BookMetadataUpdate struct {
	Title          *string
	Subtitle       *string
	Author         *string
	Narrator       *string
	Series         *string
	SeriesIndex    *float64
	ClearSeries    bool
	Year           *int
	Genre          *string
	ISBN           *string
	Description    *string
	CoverPath      *string
	Tags           *[]string
	UnlockFields   []string
	SkipFieldLocks bool
}

type MetadataStats struct {
	TotalBooks         int `json:"total_books"`
	MissingCover       int `json:"missing_cover"`
	MissingAuthor      int `json:"missing_author"`
	MissingNarrator    int `json:"missing_narrator"`
	TotalAudiobooks    int `json:"total_audiobooks"`
	MissingYear        int `json:"missing_year"`
	MissingDescription int `json:"missing_description"`
	MissingAny         int `json:"missing_any"`
}

var (
	orgSlugNonAlnum   = regexp.MustCompile(`[^a-z0-9]+`)
	reMultiSpace      = regexp.MustCompile(`\s+`)
	reRoleSuffix      = regexp.MustCompile(`(?i)\s*(?:[-–—]\s*|\(\s*)(translator|trans\.?|editor|ed\.?|narrator|illustrator|foreword|introduction|compiled\s+by)\s*\)?\s*$`)
	reAuthorSep       = regexp.MustCompile(`(?i)\s*(?:;|&|\band\b)\s*`)
	reInitialTight    = regexp.MustCompile(`\b([A-Z])\.\s*([A-Z])\.`)
	reHonorificClean  = regexp.MustCompile(`(?i)\b(?:sir|dr|mr|mrs|ms|prof|professor|rev|reverend|jr|sr|phd|ph\.d|md|m\.d|s\.j|esq)\b\.?`)
	reFolderNoiseAuth = regexp.MustCompile(`(?i)\s+(?:audiobooks?|books?)\s*$`)
)

var orgSurnameParticles = map[string]bool{
	"de": true, "del": true, "della": true, "di": true, "da": true, "du": true,
	"la": true, "le": true, "van": true, "von": true, "der": true, "den": true,
	"st": true, "saint": true, "mac": true, "mc": true,
}

var orgGenericAuthors = map[string]bool{
	"": true, "unknown": true, "unknown author": true, "artist": true,
	"various": true, "various authors": true, "anonymous": true, "none": true,
	"librivox": true, "audiobook": true, "audiobooks": true,
}

var orgCollectiveWords = map[string]bool{
	"company": true, "courses": true, "press": true, "publishing": true,
	"library": true, "books": true, "inc": true, "llc": true, "ltd": true,
	"studios": true, "productions": true, "project": true, "foundation": true,
	"university": true, "society": true, "association": true, "editors": true,
	"narrators": true, "series": true, "heresy": true, "trilogy": true,
}

func foldOrgRune(r rune) string {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'ā', 'ă', 'ą':
		return "a"
	case 'æ':
		return "ae"
	case 'ç', 'ć', 'ĉ', 'ċ', 'č':
		return "c"
	case 'ď', 'đ':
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
	case 'ţ', 'ť', 'ŧ':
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

func foldLowerASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if r < 128 {
			b.WriteRune(r)
		} else if unicode.Is(unicode.Mn, r) {
			continue
		} else {
			b.WriteString(foldOrgRune(r))
		}
	}
	return b.String()
}

func cleanAlphaNumOrg(s string) string {
	s = strings.ReplaceAll(s, "&", " and ")
	s = strings.ReplaceAll(s, "'", "")
	s = strings.ReplaceAll(s, "\u2019", "")
	s = strings.ReplaceAll(s, "\u2018", "")
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range foldLowerASCII(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

// OrgSlug produces a URL-safe slug for series, collections, and authors.
func OrgSlug(name string) string {
	folded := foldLowerASCII(name)
	folded = strings.ReplaceAll(folded, "'", "")
	folded = strings.ReplaceAll(folded, "\u2019", "")
	s := strings.Trim(orgSlugNonAlnum.ReplaceAllString(folded, "-"), "-")
	if len(s) > 80 {
		s = strings.TrimRight(s[:80], "-")
	}
	if s != "" {
		return s
	}
	h := sha1.Sum([]byte(name))
	return "item-" + hex.EncodeToString(h[:])[:10]
}

// NormalizeSeriesKey canonicalizes a series name so minor article/punctuation differences unify.
func NormalizeSeriesKey(name string) string {
	norm := cleanAlphaNumOrg(name)
	if norm == "" {
		return ""
	}
	parts := strings.Fields(norm)
	if len(parts) >= 2 && (parts[0] == "the" || parts[0] == "an" || (parts[0] == "a" && parts[1] != "to" && len(parts[1]) > 1)) {
		parts = parts[1:]
	}
	return strings.Join(parts, " ")
}

// SeriesSortName strips leading English articles for alphabetical sorting.
func SeriesSortName(name string) string {
	trimmed := strings.TrimSpace(name)
	low := strings.ToLower(trimmed)
	for _, pref := range []string{"the ", "an "} {
		if strings.HasPrefix(low, pref) && len(trimmed) > len(pref) {
			return strings.TrimSpace(trimmed[len(pref):])
		}
	}
	if strings.HasPrefix(low, "a ") && len(trimmed) > 2 {
		rest := strings.TrimSpace(trimmed[2:])
		restFields := strings.Fields(strings.ToLower(rest))
		if len(restFields) > 0 && restFields[0] != "to" && len(restFields[0]) > 1 {
			return rest
		}
	}
	return trimmed
}

func looksLikeSingleSurnameOrg(part string) bool {
	toks := strings.Fields(cleanAlphaNumOrg(part))
	if len(toks) == 1 {
		return true
	}
	if len(toks) == 2 && orgSurnameParticles[toks[0]] {
		return true
	}
	return false
}

// NormalizeAuthorDisplay cleans spacing and tight initials (e.g. "J.K. Rowling" -> "J. K. Rowling").
func NormalizeAuthorDisplay(name string) string {
	s := strings.TrimSpace(reMultiSpace.ReplaceAllString(name, " "))
	s = strings.Trim(s, ",;/- ")
	if s == "" {
		return ""
	}
	// Run twice to handle three initials like "J.R.R. Tolkien" -> "J. R. R. Tolkien".
	s = reInitialTight.ReplaceAllString(s, "$1. $2.")
	s = reInitialTight.ReplaceAllString(s, "$1. $2.")
	return strings.TrimSpace(reMultiSpace.ReplaceAllString(s, " "))
}

// NormalizeAuthorKey produces a canonical key that unifies initial spacing, dots, and case.
func NormalizeAuthorKey(name string) string {
	clean := reHonorificClean.ReplaceAllString(name, " ")
	norm := cleanAlphaNumOrg(clean)
	if norm == "" {
		return ""
	}
	fields := strings.Fields(norm)
	if len(fields) == 0 {
		return ""
	}
	var initBuf strings.Builder
	var rest []string
	for i, f := range fields {
		if i < len(fields)-1 && len(f) == 1 {
			initBuf.WriteString(f)
		} else {
			if initBuf.Len() > 0 {
				rest = append(rest, initBuf.String())
				initBuf.Reset()
			}
			rest = append(rest, f)
		}
	}
	if initBuf.Len() > 0 {
		rest = append(rest, initBuf.String())
	}
	return strings.Join(rest, " ")
}

// AuthorSortName returns "Last, First" for personal names and preserves collective/single names.
func AuthorSortName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "the ") {
		return strings.TrimSpace(s[4:])
	}
	words := strings.Fields(s)
	if len(words) < 2 {
		return s
	}
	for _, w := range words {
		if orgCollectiveWords[cleanAlphaNumOrg(w)] {
			return s
		}
	}
	// Keep trailing suffixes like Jr., III attached to first part or stripped when finding surname.
	end := len(words)
	for end > 1 {
		tok := cleanAlphaNumOrg(words[end-1])
		if tok == "jr" || tok == "sr" || tok == "ii" || tok == "iii" || tok == "iv" || tok == "md" || tok == "phd" {
			end--
			continue
		}
		break
	}
	if end < 2 {
		return s
	}
	lastStart := end - 1
	if lastStart > 1 && orgSurnameParticles[cleanAlphaNumOrg(words[lastStart-1])] {
		lastStart--
	}
	last := strings.Join(words[lastStart:end], " ")
	first := strings.Join(words[:lastStart], " ")
	if first == "" {
		return s
	}
	return last + ", " + first
}

// ParseAuthorList splits multi-author strings, flips single "Last, First", normalizes initials,
// and separates translator/editor roles.
func ParseAuthorList(raw string) []ParsedAuthor {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	// Strip release-group tildes if any leaked into author field.
	if idx := strings.IndexByte(raw, '~'); idx > 2 {
		raw = strings.TrimSpace(raw[:idx])
	}

	// First split on explicit multi-author delimiters (;, &, " and ").
	primaryChunks := reAuthorSep.Split(raw, -1)
	var expanded []string
	for _, ch := range primaryChunks {
		ch = strings.TrimSpace(ch)
		if ch == "" {
			continue
		}
		// Handle comma-separated authors vs single "Last, First".
		if strings.Contains(ch, ",") {
			parts := strings.Split(ch, ",")
			if len(parts) == 2 {
				left := strings.TrimSpace(parts[0])
				right := strings.TrimSpace(parts[1])
				rightRoleless := strings.TrimSpace(reRoleSuffix.ReplaceAllString(right, ""))
				rightNoHon := strings.TrimSpace(reHonorificClean.ReplaceAllString(rightRoleless, " "))
				// "Brown, Dan" -> "Dan Brown" (only when right has no role suffix and left is a single surname)
				if left != "" && rightNoHon != "" && !reRoleSuffix.MatchString(right) && looksLikeSingleSurnameOrg(left) && !orgCollectiveWords[cleanAlphaNumOrg(left)] && len(strings.Fields(rightNoHon)) <= 3 {
					expanded = append(expanded, right+" "+left)
					continue
				}
			}
			for _, p := range parts {
				p = strings.TrimSpace(p)
				if p != "" {
					expanded = append(expanded, p)
				}
			}
			continue
		}
		expanded = append(expanded, ch)
	}

	var out []ParsedAuthor
	seen := map[string]bool{}
	for _, item := range expanded {
		role := "author"
		if m := reRoleSuffix.FindStringSubmatch(item); len(m) >= 2 {
			rLow := strings.ToLower(strings.TrimSpace(m[1]))
			switch {
			case strings.HasPrefix(rLow, "trans"):
				role = "translator"
			case strings.HasPrefix(rLow, "ed") || strings.HasPrefix(rLow, "comp"):
				role = "editor"
			case strings.HasPrefix(rLow, "narr"):
				continue // narrators belong in narrator field, not book_authors
			}
			item = strings.TrimSpace(reRoleSuffix.ReplaceAllString(item, ""))
		}
		item = reFolderNoiseAuth.ReplaceAllString(item, "")
		item = NormalizeAuthorDisplay(item)
		key := NormalizeAuthorKey(item)
		if key == "" || orgGenericAuthors[key] {
			continue
		}
		dedupKey := role + ":" + key
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		out = append(out, ParsedAuthor{Name: item, Role: role})
	}
	return out
}

func encodeLockedFields(fields []string) string {
	norm := normalizeTags(fields)
	b, err := json.Marshal(norm)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeLockedFields(raw string) []string {
	var out []string
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func HasLockedField(locked []string, field string) bool {
	f := strings.ToLower(strings.TrimSpace(field))
	for _, x := range locked {
		if x == f {
			return true
		}
	}
	return false
}

func mergeLockedFields(existing []string, add []string, remove []string) []string {
	set := map[string]bool{}
	for _, f := range existing {
		v := strings.ToLower(strings.TrimSpace(f))
		if v != "" {
			set[v] = true
		}
	}
	for _, f := range add {
		v := strings.ToLower(strings.TrimSpace(f))
		if v != "" {
			set[v] = true
		}
	}
	for _, f := range remove {
		v := strings.ToLower(strings.TrimSpace(f))
		delete(set, v)
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- Transactional Helpers (safe with SQLite MaxOpenConns=1) ---

func allocUniqueSlugTx(tx *sql.Tx, table, baseSlug, excludeID string) string {
	if baseSlug == "" {
		baseSlug = "item"
	}
	check := func(cand string) bool {
		var n int
		var err error
		if excludeID != "" {
			err = tx.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE slug = ? AND id != ?", cand, excludeID).Scan(&n)
		} else {
			err = tx.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE slug = ?", cand).Scan(&n)
		}
		return err == nil && n == 0
	}
	if check(baseSlug) {
		return baseSlug
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d", baseSlug, i)
		if check(cand) {
			return cand
		}
	}
	return baseSlug + "-" + uuid.NewString()[:8]
}

func ensureSeriesTx(tx *sql.Tx, name string, autoCreated bool) (*SeriesRow, error) {
	name = strings.TrimSpace(reMultiSpace.ReplaceAllString(name, " "))
	normKey := NormalizeSeriesKey(name)
	if name == "" || normKey == "" {
		return nil, nil
	}
	var s SeriesRow
	var autoInt int
	err := tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series WHERE norm_key = ?
	`, normKey).Scan(&s.ID, &s.Slug, &s.Name, &s.SortName, &s.NormKey, &s.Description, &s.CoverPath, &autoInt, &s.CreatedAt, &s.UpdatedAt)
	if err == nil {
		s.AutoCreated = autoInt != 0
		return &s, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	now := nowUTC()
	s = SeriesRow{
		ID:          "ser-" + uuid.NewString()[:12],
		Slug:        allocUniqueSlugTx(tx, "series", OrgSlug(name), ""),
		Name:        name,
		SortName:    SeriesSortName(name),
		NormKey:     normKey,
		AutoCreated: autoCreated,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if _, err := tx.Exec(`
		INSERT INTO series (id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, '', '', ?, ?, ?)
	`, s.ID, s.Slug, s.Name, s.SortName, s.NormKey, boolToInt(s.AutoCreated), s.CreatedAt, s.UpdatedAt); err != nil {
		return nil, err
	}
	return &s, nil
}

func ensureAuthorTx(tx *sql.Tx, name string) (*AuthorRow, error) {
	name = NormalizeAuthorDisplay(name)
	normKey := NormalizeAuthorKey(name)
	if name == "" || normKey == "" || orgGenericAuthors[normKey] {
		return nil, nil
	}
	var a AuthorRow
	err := tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, bio, created_at, updated_at
		FROM authors WHERE norm_key = ?
	`, normKey).Scan(&a.ID, &a.Slug, &a.Name, &a.SortName, &a.NormKey, &a.Bio, &a.CreatedAt, &a.UpdatedAt)
	if err == nil {
		return &a, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	now := nowUTC()
	a = AuthorRow{
		ID:        "aut-" + uuid.NewString()[:12],
		Slug:      allocUniqueSlugTx(tx, "authors", OrgSlug(name), ""),
		Name:      name,
		SortName:  AuthorSortName(name),
		NormKey:   normKey,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := tx.Exec(`
		INSERT INTO authors (id, slug, name, sort_name, norm_key, bio, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, '', ?, ?)
	`, a.ID, a.Slug, a.Name, a.SortName, a.NormKey, a.CreatedAt, a.UpdatedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

func syncBookPrimarySeriesTx(tx *sql.Tx, bookSlug, seriesName string, sequence float64, seqLabel, source string, clearPrimary bool) error {
	seriesName = strings.TrimSpace(reMultiSpace.ReplaceAllString(seriesName, " "))
	if seriesName == "" {
		if !clearPrimary {
			return nil
		}
		if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ? AND is_primary = 1`, bookSlug); err != nil {
			return err
		}
		// Promote any remaining secondary series to primary if one exists.
		var nextID, nextName string
		var nextSeq float64
		err := tx.QueryRow(`
			SELECT bs.series_id, s.name, bs.sequence
			FROM book_series bs JOIN series s ON s.id = bs.series_id
			WHERE bs.book_slug = ?
			ORDER BY bs.rowid ASC LIMIT 1
		`, bookSlug).Scan(&nextID, &nextName, &nextSeq)
		if err == nil && nextID != "" {
			_, _ = tx.Exec(`UPDATE book_series SET is_primary = 1 WHERE book_slug = ? AND series_id = ?`, bookSlug, nextID)
			_, _ = tx.Exec(`UPDATE books SET series = ?, series_index = ? WHERE slug = ?`, nextName, nextSeq, bookSlug)
		} else {
			_, _ = tx.Exec(`UPDATE books SET series = '', series_index = 0 WHERE slug = ?`, bookSlug)
		}
		return nil
	}

	ser, err := ensureSeriesTx(tx, seriesName, source != "manual")
	if err != nil || ser == nil {
		return err
	}
	// Replace any previous primary series link if pointing to a different series.
	if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ? AND is_primary = 1 AND series_id != ?`, bookSlug, ser.ID); err != nil {
		return err
	}
	if source == "" {
		source = "scan"
	}
	if _, err := tx.Exec(`
		INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
		VALUES (?, ?, ?, ?, 1, ?)
		ON CONFLICT(book_slug, series_id) DO UPDATE SET
			sequence = excluded.sequence,
			sequence_label = CASE WHEN excluded.sequence_label != '' THEN excluded.sequence_label ELSE book_series.sequence_label END,
			is_primary = 1,
			source = excluded.source
	`, bookSlug, ser.ID, sequence, strings.TrimSpace(seqLabel), source); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE books SET series = ?, series_index = ? WHERE slug = ?`, ser.Name, sequence, bookSlug)
	return err
}

func syncBookAuthorsTx(tx *sql.Tx, bookSlug, rawAuthor string) error {
	if _, err := tx.Exec(`DELETE FROM book_authors WHERE book_slug = ?`, bookSlug); err != nil {
		return err
	}
	parsed := ParseAuthorList(rawAuthor)
	for i, pa := range parsed {
		aut, err := ensureAuthorTx(tx, pa.Name)
		if err != nil {
			return err
		}
		if aut == nil {
			continue
		}
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO book_authors (book_slug, author_id, role, position)
			VALUES (?, ?, ?, ?)
		`, bookSlug, aut.ID, pa.Role, i); err != nil {
			return err
		}
	}
	return nil
}

func refreshBookDenormalizedAuthorTx(tx *sql.Tx, bookSlug string) error {
	rows, err := tx.Query(`
		SELECT a.name
		FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id
		WHERE ba.book_slug = ? AND ba.role = 'author'
		ORDER BY ba.position ASC, a.name COLLATE NOCASE ASC
	`, bookSlug)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil && n != "" {
			names = append(names, n)
		}
	}
	rows.Close()
	if len(names) == 0 {
		return nil
	}
	_, err = tx.Exec(`UPDATE books SET author = ?, updated_at = ? WHERE slug = ?`, strings.Join(names, ", "), nowUTC(), bookSlug)
	return err
}

func lockBookFieldsTx(tx *sql.Tx, bookSlug string, add []string, remove []string) error {
	var raw string
	if err := tx.QueryRow(`SELECT COALESCE(locked_fields_json, '[]') FROM books WHERE slug = ?`, bookSlug).Scan(&raw); err != nil {
		return err
	}
	next := mergeLockedFields(decodeLockedFields(raw), add, remove)
	_, err := tx.Exec(`UPDATE books SET locked_fields_json = ? WHERE slug = ?`, encodeLockedFields(next), bookSlug)
	return err
}

func pruneEmptyAutoSeriesTx(tx *sql.Tx) {
	_, _ = tx.Exec(`
		DELETE FROM series
		WHERE auto_created = 1
		  AND description = ''
		  AND cover_path = ''
		  AND NOT EXISTS (SELECT 1 FROM book_series bs WHERE bs.series_id = series.id)
		  AND NOT EXISTS (SELECT 1 FROM collection_items ci WHERE ci.item_type = 'series' AND ci.item_id = series.id)
	`)
}

func pruneEmptyAuthorsTx(tx *sql.Tx) {
	_, _ = tx.Exec(`
		DELETE FROM authors
		WHERE bio = ''
		  AND NOT EXISTS (SELECT 1 FROM book_authors ba WHERE ba.author_id = authors.id)
	`)
}

// --- Backfill & Book Relation Sync ---

// BackfillOrganization idempotently ensures every book has normalized series/author relational links.
func (d *DB) BackfillOrganization() error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type rowSeed struct {
		slug      string
		author    string
		series    string
		seriesIdx float64
	}
	rows, err := tx.Query(`SELECT slug, author, series, series_index FROM books`)
	if err != nil {
		return err
	}
	var seeds []rowSeed
	for rows.Next() {
		var s rowSeed
		if rows.Scan(&s.slug, &s.author, &s.series, &s.seriesIdx) == nil {
			seeds = append(seeds, s)
		}
	}
	rows.Close()

	hasSeries := map[string]bool{}
	if sr, err := tx.Query(`SELECT DISTINCT book_slug FROM book_series`); err == nil {
		for sr.Next() {
			var slug string
			if sr.Scan(&slug) == nil {
				hasSeries[slug] = true
			}
		}
		sr.Close()
	}
	hasAuthors := map[string]bool{}
	if ar, err := tx.Query(`SELECT DISTINCT book_slug FROM book_authors`); err == nil {
		for ar.Next() {
			var slug string
			if ar.Scan(&slug) == nil {
				hasAuthors[slug] = true
			}
		}
		ar.Close()
	}

	for _, b := range seeds {
		if b.series != "" && !hasSeries[b.slug] {
			if err := syncBookPrimarySeriesTx(tx, b.slug, b.series, b.seriesIdx, "", "scan", false); err != nil {
				return err
			}
		}
		if b.author != "" && !hasAuthors[b.slug] {
			if err := syncBookAuthorsTx(tx, b.slug, b.author); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// SyncBookRelations updates a book's normalized series and author links from its books row values.
func (d *DB) SyncBookRelations(bookSlug, rawAuthor, seriesName string, seriesIndex float64, clearSeries bool) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := syncBookPrimarySeriesTx(tx, bookSlug, seriesName, seriesIndex, "", "scan", clearSeries); err != nil {
		return err
	}
	if err := syncBookAuthorsTx(tx, bookSlug, rawAuthor); err != nil {
		return err
	}
	pruneEmptyAutoSeriesTx(tx)
	pruneEmptyAuthorsTx(tx)
	return tx.Commit()
}

// ListPrimarySeriesSlugs returns map[book_slug] -> primary series slug for fast enrichment.
func (d *DB) ListPrimarySeriesSlugs() (map[string]string, error) {
	rows, err := d.sql.Query(`
		SELECT bs.book_slug, s.slug
		FROM book_series bs
		JOIN series s ON s.id = bs.series_id
		WHERE bs.is_primary = 1
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var bSlug, sSlug string
		if rows.Scan(&bSlug, &sSlug) == nil {
			out[bSlug] = sSlug
		}
	}
	return out, nil
}

// --- Book Metadata Updates & Locks (no sidecar book.toml required for external books) ---

func (d *DB) UpdateBookMetadataInDB(slug string, upd BookMetadataUpdate) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var title, subtitle, author, narrator, series, genre, isbn, desc, coverPath, tagsRaw, locksRaw string
	var seriesIdx float64
	var year int
	if err := tx.QueryRow(`
		SELECT title, subtitle, author, narrator, series, series_index, year, genre,
		       COALESCE(isbn, ''), COALESCE(description, ''), COALESCE(cover_path, ''),
		       tags_json, COALESCE(locked_fields_json, '[]')
		FROM books WHERE slug = ?
	`, slug).Scan(&title, &subtitle, &author, &narrator, &series, &seriesIdx, &year, &genre, &isbn, &desc, &coverPath, &tagsRaw, &locksRaw); err != nil {
		return err
	}

	var toLock []string
	authorChanged := false
	seriesChanged := false
	clearSeries := upd.ClearSeries

	if upd.Title != nil {
		v := strings.TrimSpace(*upd.Title)
		if v != "" {
			title = v
			toLock = append(toLock, "title")
		}
	}
	if upd.Subtitle != nil {
		subtitle = strings.TrimSpace(*upd.Subtitle)
		toLock = append(toLock, "subtitle")
	}
	if upd.Author != nil {
		author = strings.TrimSpace(*upd.Author)
		authorChanged = true
		toLock = append(toLock, "author")
	}
	if upd.Narrator != nil {
		narrator = strings.TrimSpace(*upd.Narrator)
		toLock = append(toLock, "narrator")
	}
	if upd.ClearSeries {
		series = ""
		seriesIdx = 0
		seriesChanged = true
		toLock = append(toLock, "series")
	} else {
		if upd.Series != nil {
			v := strings.TrimSpace(*upd.Series)
			series = v
			seriesChanged = true
			if v == "" {
				seriesIdx = 0
				clearSeries = true
			}
			toLock = append(toLock, "series")
		}
		if upd.SeriesIndex != nil {
			seriesIdx = *upd.SeriesIndex
			if seriesIdx < 0 {
				seriesIdx = 0
			}
			seriesChanged = true
			toLock = append(toLock, "series")
		}
	}
	if upd.Year != nil {
		year = *upd.Year
		toLock = append(toLock, "year")
	}
	if upd.Genre != nil {
		genre = strings.TrimSpace(*upd.Genre)
		toLock = append(toLock, "genre")
	}
	if upd.ISBN != nil {
		isbn = NormalizeISBN(*upd.ISBN)
		if isbn == "" {
			isbn = strings.TrimSpace(*upd.ISBN)
		}
		toLock = append(toLock, "isbn")
	}
	if upd.Description != nil {
		desc = TruncateRunes(strings.TrimSpace(*upd.Description), 4000)
		toLock = append(toLock, "description")
	}
	if upd.CoverPath != nil {
		coverPath = strings.TrimSpace(*upd.CoverPath)
		toLock = append(toLock, "cover")
	}
	if upd.Tags != nil {
		tagsRaw = encodeTags(*upd.Tags)
		toLock = append(toLock, "tags")
	}
	if upd.SkipFieldLocks {
		toLock = nil
	}
	nextLocks := mergeLockedFields(decodeLockedFields(locksRaw), toLock, upd.UnlockFields)

	if _, err := tx.Exec(`
		UPDATE books
		SET title = ?, subtitle = ?, author = ?, narrator = ?, series = ?, series_index = ?,
		    year = ?, genre = ?, isbn = ?, description = ?, cover_path = ?, tags_json = ?,
		    locked_fields_json = ?, updated_at = ?
		WHERE slug = ?
	`, title, subtitle, author, narrator, series, seriesIdx, year, genre, isbn, desc, coverPath, tagsRaw, encodeLockedFields(nextLocks), nowUTC(), slug); err != nil {
		return err
	}

	if seriesChanged {
		src := "manual"
		if upd.SkipFieldLocks {
			src = "scan"
		}
		if err := syncBookPrimarySeriesTx(tx, slug, series, seriesIdx, "", src, clearSeries); err != nil {
			return err
		}
	}
	if authorChanged {
		if err := syncBookAuthorsTx(tx, slug, author); err != nil {
			return err
		}
	}
	pruneEmptyAutoSeriesTx(tx)
	pruneEmptyAuthorsTx(tx)
	return tx.Commit()
}

func (d *DB) UnlockBookFields(slug string, fields []string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(fields) == 0 {
		if _, err := tx.Exec(`UPDATE books SET locked_fields_json = '[]' WHERE slug = ?`, slug); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := lockBookFieldsTx(tx, slug, nil, fields); err != nil {
		return err
	}
	return tx.Commit()
}

// GetMetadataStats summarizes how many visible library books are missing covers or metadata fields.
func (d *DB) GetMetadataStats() (MetadataStats, error) {
	var st MetadataStats
	const missingAuthorExpr = `LOWER(TRIM(COALESCE(author, ''))) IN ('', 'artist', 'author', 'unknown', 'unknown author', 'unknown artist', 'various', 'various authors', 'various artists', 'track', 'none', 'anonymous', 'audiobook', 'audiobooks')`
	err := d.sql.QueryRow(`
		SELECT
			COUNT(*) AS total_books,
			COALESCE(SUM(CASE WHEN COALESCE(cover_path, '') = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN ` + missingAuthorExpr + ` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN (audio_source = 'imported' OR has_epub = 0) AND COALESCE(narrator, '') = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN audio_source = 'imported' OR has_epub = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(year, 0) = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(description, '') = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(cover_path, '') = '' OR ` + missingAuthorExpr + ` OR COALESCE(year, 0) = 0 OR COALESCE(description, '') = '' OR ((audio_source = 'imported' OR has_epub = 0) AND COALESCE(narrator, '') = '') THEN 1 ELSE 0 END), 0)
		FROM books
		WHERE COALESCE(hidden, 0) = 0 AND COALESCE(missing, 0) = 0
	`).Scan(
		&st.TotalBooks,
		&st.MissingCover,
		&st.MissingAuthor,
		&st.MissingNarrator,
		&st.TotalAudiobooks,
		&st.MissingYear,
		&st.MissingDescription,
		&st.MissingAny,
	)
	return st, err
}

func (d *DB) BulkAddRemoveBookTags(bookSlugs []string, addTags, removeTags []string) (int, error) {
	add := normalizeTags(addTags)
	rem := normalizeTags(removeTags)
	if len(bookSlugs) == 0 || (len(add) == 0 && len(rem) == 0) {
		return 0, nil
	}
	remSet := map[string]bool{}
	for _, r := range rem {
		remSet[r] = true
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := nowUTC()
	updated := 0
	for _, slug := range bookSlugs {
		var rawTags, rawLocks string
		if err := tx.QueryRow(`SELECT tags_json, COALESCE(locked_fields_json, '[]') FROM books WHERE slug = ?`, slug).Scan(&rawTags, &rawLocks); err != nil {
			continue
		}
		cur := decodeTags(rawTags)
		set := map[string]bool{}
		for _, t := range cur {
			if !remSet[t] {
				set[t] = true
			}
		}
		for _, t := range add {
			set[t] = true
		}
		next := make([]string, 0, len(set))
		for t := range set {
			next = append(next, t)
		}
		sort.Strings(next)
		nextLocks := mergeLockedFields(decodeLockedFields(rawLocks), []string{"tags"}, nil)
		if _, err := tx.Exec(`UPDATE books SET tags_json = ?, locked_fields_json = ?, updated_at = ? WHERE slug = ?`,
			encodeTags(next), encodeLockedFields(nextLocks), now, slug); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, tx.Commit()
}

// --- Series CRUD ---

func scanSeriesRow(sc interface{ Scan(...any) error }) (*SeriesRow, error) {
	var s SeriesRow
	var auto int
	if err := sc.Scan(&s.ID, &s.Slug, &s.Name, &s.SortName, &s.NormKey, &s.Description, &s.CoverPath, &auto, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return nil, err
	}
	s.AutoCreated = auto != 0
	return &s, nil
}

func (d *DB) ListSeries() ([]SeriesRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series
		ORDER BY sort_name COLLATE NOCASE ASC, name COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesRow{}
	for rows.Next() {
		s, err := scanSeriesRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, nil
}

func (d *DB) GetSeriesBySlug(slug string) (*SeriesRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series WHERE slug = ?
	`, slug)
	s, err := scanSeriesRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (d *DB) GetSeriesByID(id string) (*SeriesRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series WHERE id = ?
	`, id)
	s, err := scanSeriesRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (d *DB) CreateSeries(name, description string) (*SeriesRow, error) {
	name = strings.TrimSpace(reMultiSpace.ReplaceAllString(name, " "))
	normKey := NormalizeSeriesKey(name)
	if name == "" || normKey == "" {
		return nil, fmt.Errorf("series name is required")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s, err := ensureSeriesTx(tx, name, false)
	if err != nil {
		return nil, err
	}
	now := nowUTC()
	desc := TruncateRunes(strings.TrimSpace(description), 4000)
	if _, err := tx.Exec(`
		UPDATE series SET name = ?, sort_name = ?, description = CASE WHEN ? != '' THEN ? ELSE description END,
		       auto_created = 0, updated_at = ?
		WHERE id = ?
	`, name, SeriesSortName(name), desc, desc, now, s.ID); err != nil {
		return nil, err
	}
	s.Name = name
	s.SortName = SeriesSortName(name)
	if desc != "" {
		s.Description = desc
	}
	s.AutoCreated = false
	s.UpdatedAt = now
	return s, tx.Commit()
}

func (d *DB) UpdateSeries(slug string, name, description, coverPath *string) (*SeriesRow, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cur, err := scanSeriesRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series WHERE slug = ?
	`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	nameChanged := false
	if name != nil {
		v := strings.TrimSpace(reMultiSpace.ReplaceAllString(*name, " "))
		if v == "" {
			return nil, fmt.Errorf("series name cannot be empty")
		}
		nk := NormalizeSeriesKey(v)
		if nk == "" {
			return nil, fmt.Errorf("invalid series name")
		}
		// Check norm_key conflict against another series.
		var conflictSlug string
		if cErr := tx.QueryRow(`SELECT slug FROM series WHERE norm_key = ? AND id != ?`, nk, cur.ID).Scan(&conflictSlug); cErr == nil && conflictSlug != "" {
			return nil, fmt.Errorf("another series (%q) already uses that name — merge them instead", conflictSlug)
		}
		cur.Name = v
		cur.SortName = SeriesSortName(v)
		cur.NormKey = nk
		cur.Slug = allocUniqueSlugTx(tx, "series", OrgSlug(v), cur.ID)
		nameChanged = true
	}
	if description != nil {
		cur.Description = TruncateRunes(strings.TrimSpace(*description), 4000)
	}
	if coverPath != nil {
		cur.CoverPath = strings.TrimSpace(*coverPath)
	}
	cur.AutoCreated = false
	cur.UpdatedAt = nowUTC()

	if _, err := tx.Exec(`
		UPDATE series SET slug = ?, name = ?, sort_name = ?, norm_key = ?, description = ?, cover_path = ?, auto_created = 0, updated_at = ?
		WHERE id = ?
	`, cur.Slug, cur.Name, cur.SortName, cur.NormKey, cur.Description, cur.CoverPath, cur.UpdatedAt, cur.ID); err != nil {
		return nil, err
	}

	if nameChanged {
		// Propagate renamed series to all primary member books and lock their series field.
		rows, err := tx.Query(`SELECT book_slug FROM book_series WHERE series_id = ? AND is_primary = 1`, cur.ID)
		if err != nil {
			return nil, err
		}
		var bSlugs []string
		for rows.Next() {
			var bs string
			if rows.Scan(&bs) == nil {
				bSlugs = append(bSlugs, bs)
			}
		}
		rows.Close()
		for _, bs := range bSlugs {
			_, _ = tx.Exec(`UPDATE books SET series = ?, updated_at = ? WHERE slug = ?`, cur.Name, cur.UpdatedAt, bs)
			_ = lockBookFieldsTx(tx, bs, []string{"series"}, nil)
		}
	}
	return cur, tx.Commit()
}

func (d *DB) DeleteSeries(slug string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var id string
	if err := tx.QueryRow(`SELECT id FROM series WHERE slug = ?`, slug).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}

	rows, err := tx.Query(`SELECT book_slug FROM book_series WHERE series_id = ? AND is_primary = 1`, id)
	if err != nil {
		return err
	}
	var primaryBooks []string
	for rows.Next() {
		var bs string
		if rows.Scan(&bs) == nil {
			primaryBooks = append(primaryBooks, bs)
		}
	}
	rows.Close()

	if _, err := tx.Exec(`DELETE FROM book_series WHERE series_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM collection_items WHERE item_type = 'series' AND item_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM series WHERE id = ?`, id); err != nil {
		return err
	}
	for _, bs := range primaryBooks {
		if err := syncBookPrimarySeriesTx(tx, bs, "", 0, "", "manual", true); err != nil {
			return err
		}
		_ = lockBookFieldsTx(tx, bs, []string{"series"}, nil)
	}
	return tx.Commit()
}

func (d *DB) MergeSeries(targetSlug, sourceSlug string) (*SeriesRow, error) {
	if targetSlug == "" || sourceSlug == "" || targetSlug == sourceSlug {
		return nil, fmt.Errorf("invalid merge slugs")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	target, err := scanSeriesRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series WHERE slug = ?
	`, targetSlug))
	if err != nil {
		return nil, fmt.Errorf("target series %q not found", targetSlug)
	}
	source, err := scanSeriesRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series WHERE slug = ?
	`, sourceSlug))
	if err != nil {
		return nil, fmt.Errorf("source series %q not found", sourceSlug)
	}

	// Move book_series links from source -> target.
	rows, err := tx.Query(`SELECT book_slug, sequence, sequence_label, is_primary FROM book_series WHERE series_id = ?`, source.ID)
	if err != nil {
		return nil, err
	}
	type linkRow struct {
		bookSlug  string
		seq       float64
		label     string
		isPrimary int
	}
	var links []linkRow
	for rows.Next() {
		var l linkRow
		if rows.Scan(&l.bookSlug, &l.seq, &l.label, &l.isPrimary) == nil {
			links = append(links, l)
		}
	}
	rows.Close()

	now := nowUTC()
	for _, l := range links {
		if _, err := tx.Exec(`
			INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
			VALUES (?, ?, ?, ?, ?, 'manual')
			ON CONFLICT(book_slug, series_id) DO UPDATE SET
				sequence = CASE WHEN book_series.sequence <= 0 THEN excluded.sequence ELSE book_series.sequence END,
				sequence_label = CASE WHEN book_series.sequence_label = '' THEN excluded.sequence_label ELSE book_series.sequence_label END,
				is_primary = CASE WHEN book_series.is_primary = 1 OR excluded.is_primary = 1 THEN 1 ELSE 0 END,
				source = 'manual'
		`, l.bookSlug, target.ID, l.seq, l.label, l.isPrimary); err != nil {
			return nil, err
		}
		if l.isPrimary != 0 {
			_, _ = tx.Exec(`UPDATE books SET series = ?, updated_at = ? WHERE slug = ?`, target.Name, now, l.bookSlug)
			_ = lockBookFieldsTx(tx, l.bookSlug, []string{"series"}, nil)
		}
	}
	_, _ = tx.Exec(`DELETE FROM book_series WHERE series_id = ?`, source.ID)

	// Repoint any collection_items referencing source series to target series.
	_, _ = tx.Exec(`
		INSERT OR IGNORE INTO collection_items (collection_id, item_type, item_id, position, added_at)
		SELECT collection_id, 'series', ?, position, added_at FROM collection_items
		WHERE item_type = 'series' AND item_id = ?
	`, target.ID, source.ID)
	_, _ = tx.Exec(`DELETE FROM collection_items WHERE item_type = 'series' AND item_id = ?`, source.ID)

	// Carry over description/cover if target lacked them.
	if target.Description == "" && source.Description != "" {
		target.Description = source.Description
	}
	if target.CoverPath == "" && source.CoverPath != "" {
		target.CoverPath = source.CoverPath
	}
	target.AutoCreated = false
	target.UpdatedAt = now
	_, _ = tx.Exec(`UPDATE series SET description = ?, cover_path = ?, auto_created = 0, updated_at = ? WHERE id = ?`,
		target.Description, target.CoverPath, target.UpdatedAt, target.ID)
	_, _ = tx.Exec(`DELETE FROM series WHERE id = ?`, source.ID)

	return target, tx.Commit()
}

// SetSeriesBooks replaces or updates the ordered member books of a series (and locks their series field).
func (d *DB) SetSeriesBooks(seriesSlug string, entries []SeriesBookOrderEntry, replaceAll bool) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	ser, err := scanSeriesRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at
		FROM series WHERE slug = ?
	`, seriesSlug))
	if err != nil {
		return fmt.Errorf("series %q not found", seriesSlug)
	}

	now := nowUTC()
	keep := map[string]bool{}
	for _, e := range entries {
		if e.BookSlug == "" {
			continue
		}
		keep[e.BookSlug] = true
		seq := e.Sequence
		if seq < 0 {
			seq = 0
		}
		// Check if book already has a different primary series; if not, make this primary.
		var otherPrimary int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM book_series WHERE book_slug = ? AND is_primary = 1 AND series_id != ?`, e.BookSlug, ser.ID).Scan(&otherPrimary)
		isPrim := 1
		if otherPrimary > 0 {
			// When explicitly adding to a series via bulk/series manager, make it primary unless already secondary.
			var alreadySecondary int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM book_series WHERE book_slug = ? AND series_id = ? AND is_primary = 0`, e.BookSlug, ser.ID).Scan(&alreadySecondary)
			if alreadySecondary > 0 {
				isPrim = 0
			} else {
				_, _ = tx.Exec(`UPDATE book_series SET is_primary = 0 WHERE book_slug = ? AND series_id != ?`, e.BookSlug, ser.ID)
			}
		}
		if _, err := tx.Exec(`
			INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
			VALUES (?, ?, ?, ?, ?, 'manual')
			ON CONFLICT(book_slug, series_id) DO UPDATE SET
				sequence = excluded.sequence,
				sequence_label = excluded.sequence_label,
				is_primary = excluded.is_primary,
				source = 'manual'
		`, e.BookSlug, ser.ID, seq, strings.TrimSpace(e.SequenceLabel), isPrim); err != nil {
			return err
		}
		if isPrim == 1 {
			_, _ = tx.Exec(`UPDATE books SET series = ?, series_index = ?, updated_at = ? WHERE slug = ?`, ser.Name, seq, now, e.BookSlug)
		}
		locks := []string{"series"}
		if e.Year != nil && *e.Year >= 1000 && *e.Year <= 2100 {
			_, _ = tx.Exec(`UPDATE books SET year = ?, updated_at = ? WHERE slug = ?`, *e.Year, now, e.BookSlug)
			locks = append(locks, "year")
		}
		_ = lockBookFieldsTx(tx, e.BookSlug, locks, nil)
	}

	if replaceAll {
		rows, err := tx.Query(`SELECT book_slug, is_primary FROM book_series WHERE series_id = ?`, ser.ID)
		if err != nil {
			return err
		}
		var removedPrimary []string
		var removedAll []string
		for rows.Next() {
			var bs string
			var ip int
			if rows.Scan(&bs, &ip) == nil && !keep[bs] {
				removedAll = append(removedAll, bs)
				if ip != 0 {
					removedPrimary = append(removedPrimary, bs)
				}
			}
		}
		rows.Close()
		for _, bs := range removedAll {
			_, _ = tx.Exec(`DELETE FROM book_series WHERE book_slug = ? AND series_id = ?`, bs, ser.ID)
			_ = lockBookFieldsTx(tx, bs, []string{"series"}, nil)
		}
		for _, bs := range removedPrimary {
			_ = syncBookPrimarySeriesTx(tx, bs, "", 0, "", "manual", true)
		}
	}

	_, _ = tx.Exec(`UPDATE series SET auto_created = 0, updated_at = ? WHERE id = ?`, now, ser.ID)
	return tx.Commit()
}

// SetBookSeriesMemberships replaces all series memberships for a single book (supporting multi-series).
func (d *DB) SetBookSeriesMemberships(bookSlug string, inputs []BookSeriesInput) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ?`, bookSlug); err != nil {
		return err
	}

	primaryName := ""
	var primarySeq float64
	hasPrimary := false
	for _, in := range inputs {
		if in.IsPrimary {
			hasPrimary = true
			break
		}
	}

	for i, in := range inputs {
		name := strings.TrimSpace(in.SeriesName)
		if name == "" && in.SeriesSlug != "" {
			_ = tx.QueryRow(`SELECT name FROM series WHERE slug = ?`, in.SeriesSlug).Scan(&name)
		}
		if name == "" {
			continue
		}
		ser, err := ensureSeriesTx(tx, name, false)
		if err != nil || ser == nil {
			return err
		}
		isPrim := in.IsPrimary || (!hasPrimary && i == 0)
		if isPrim && primaryName != "" {
			isPrim = false
		}
		seq := in.Sequence
		if seq < 0 {
			seq = 0
		}
		if _, err := tx.Exec(`
			INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
			VALUES (?, ?, ?, ?, ?, 'manual')
			ON CONFLICT(book_slug, series_id) DO UPDATE SET
				sequence = excluded.sequence,
				sequence_label = excluded.sequence_label,
				is_primary = excluded.is_primary,
				source = 'manual'
		`, bookSlug, ser.ID, seq, strings.TrimSpace(in.SequenceLabel), boolToInt(isPrim)); err != nil {
			return err
		}
		if isPrim {
			primaryName = ser.Name
			primarySeq = seq
		}
	}

	if _, err := tx.Exec(`UPDATE books SET series = ?, series_index = ?, updated_at = ? WHERE slug = ?`,
		primaryName, primarySeq, nowUTC(), bookSlug); err != nil {
		return err
	}
	_ = lockBookFieldsTx(tx, bookSlug, []string{"series"}, nil)
	pruneEmptyAutoSeriesTx(tx)
	return tx.Commit()
}

func (d *DB) ListBookSeriesLinksForBook(bookSlug string) ([]BookSeriesLink, error) {
	rows, err := d.sql.Query(`
		SELECT bs.book_slug, bs.series_id, s.slug, s.name, bs.sequence, bs.sequence_label, bs.is_primary, bs.source
		FROM book_series bs
		JOIN series s ON s.id = bs.series_id
		WHERE bs.book_slug = ?
		ORDER BY bs.is_primary DESC, s.sort_name COLLATE NOCASE ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookSeriesLink{}
	for rows.Next() {
		var l BookSeriesLink
		var ip int
		if err := rows.Scan(&l.BookSlug, &l.SeriesID, &l.SeriesSlug, &l.SeriesName, &l.Sequence, &l.SequenceLabel, &ip, &l.Source); err != nil {
			return nil, err
		}
		l.IsPrimary = ip != 0
		out = append(out, l)
	}
	return out, nil
}

func (d *DB) ListAllBookSeriesLinks() ([]BookSeriesLink, error) {
	rows, err := d.sql.Query(`
		SELECT bs.book_slug, bs.series_id, s.slug, s.name, bs.sequence, bs.sequence_label, bs.is_primary, bs.source
		FROM book_series bs
		JOIN series s ON s.id = bs.series_id
		ORDER BY bs.series_id ASC,
		         CASE WHEN bs.sequence > 0 THEN 0 ELSE 1 END ASC,
		         bs.sequence ASC,
		         bs.book_slug ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookSeriesLink{}
	for rows.Next() {
		var l BookSeriesLink
		var ip int
		if err := rows.Scan(&l.BookSlug, &l.SeriesID, &l.SeriesSlug, &l.SeriesName, &l.Sequence, &l.SequenceLabel, &ip, &l.Source); err != nil {
			return nil, err
		}
		l.IsPrimary = ip != 0
		out = append(out, l)
	}
	return out, nil
}

// --- Collections CRUD ---

func scanCollectionRow(sc interface{ Scan(...any) error }) (*CollectionRow, error) {
	var c CollectionRow
	var col, auto int
	if err := sc.Scan(&c.ID, &c.Slug, &c.Name, &c.SortName, &c.Description, &c.CoverPath, &c.Kind, &col, &c.OwnerUserID, &auto, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.CollapseOnShelf = col != 0
	c.AutoCreated = auto != 0
	return &c, nil
}

func normalizeCollectionKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "universe":
		return "universe"
	case "catalog":
		return "catalog"
	default:
		return "manual"
	}
}

func (d *DB) ListCollectionsForUser(userID string) ([]CollectionRow, error) {
	userID = normUserID(userID)
	rows, err := d.sql.Query(`
		SELECT id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at
		FROM collections
		WHERE owner_user_id = '' OR owner_user_id = ?
		ORDER BY CASE WHEN owner_user_id = '' THEN 0 ELSE 1 END ASC, sort_name COLLATE NOCASE ASC, name COLLATE NOCASE ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectionRow{}
	for rows.Next() {
		c, err := scanCollectionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, nil
}

func (d *DB) GetCollectionBySlug(slug string) (*CollectionRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at
		FROM collections WHERE slug = ?
	`, slug)
	c, err := scanCollectionRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

func (d *DB) GetCollectionByID(id string) (*CollectionRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at
		FROM collections WHERE id = ?
	`, id)
	c, err := scanCollectionRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

func (d *DB) CreateCollection(name, description, kind string, collapseOnShelf bool, ownerUserID string, autoCreated bool) (*CollectionRow, error) {
	name = strings.TrimSpace(reMultiSpace.ReplaceAllString(name, " "))
	if name == "" {
		return nil, fmt.Errorf("collection name is required")
	}
	if ownerUserID != "" {
		ownerUserID = normUserID(ownerUserID)
	}
	kind = normalizeCollectionKind(kind)
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now := nowUTC()
	c := CollectionRow{
		ID:              "col-" + uuid.NewString()[:12],
		Slug:            allocUniqueSlugTx(tx, "collections", OrgSlug(name), ""),
		Name:            name,
		SortName:        SeriesSortName(name),
		Description:     TruncateRunes(strings.TrimSpace(description), 4000),
		Kind:            kind,
		CollapseOnShelf: collapseOnShelf,
		OwnerUserID:     ownerUserID,
		AutoCreated:     autoCreated,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if _, err := tx.Exec(`
		INSERT INTO collections (id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?)
	`, c.ID, c.Slug, c.Name, c.SortName, c.Description, c.Kind, boolToInt(c.CollapseOnShelf), c.OwnerUserID, boolToInt(c.AutoCreated), c.CreatedAt, c.UpdatedAt); err != nil {
		return nil, err
	}
	return &c, tx.Commit()
}

// EnsureAutoCollection finds an existing shared collection matching name (case-insensitive) or creates one.
func (d *DB) EnsureAutoCollection(name, kind string, collapseOnShelf bool) (*CollectionRow, error) {
	name = strings.TrimSpace(reMultiSpace.ReplaceAllString(name, " "))
	if name == "" {
		return nil, nil
	}
	row := d.sql.QueryRow(`
		SELECT id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at
		FROM collections WHERE owner_user_id = '' AND LOWER(name) = LOWER(?) LIMIT 1
	`, name)
	if existing, err := scanCollectionRow(row); err == nil {
		return existing, nil
	}
	return d.CreateCollection(name, "", kind, collapseOnShelf, "", true)
}

func (d *DB) UpdateCollection(slug string, name, description, kind, coverPath *string, collapseOnShelf *bool) (*CollectionRow, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cur, err := scanCollectionRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at
		FROM collections WHERE slug = ?
	`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if name != nil {
		v := strings.TrimSpace(reMultiSpace.ReplaceAllString(*name, " "))
		if v == "" {
			return nil, fmt.Errorf("collection name cannot be empty")
		}
		cur.Name = v
		cur.SortName = SeriesSortName(v)
		cur.Slug = allocUniqueSlugTx(tx, "collections", OrgSlug(v), cur.ID)
	}
	if description != nil {
		cur.Description = TruncateRunes(strings.TrimSpace(*description), 4000)
	}
	if kind != nil {
		cur.Kind = normalizeCollectionKind(*kind)
	}
	if coverPath != nil {
		cur.CoverPath = strings.TrimSpace(*coverPath)
	}
	if collapseOnShelf != nil {
		cur.CollapseOnShelf = *collapseOnShelf
	}
	cur.AutoCreated = false
	cur.UpdatedAt = nowUTC()

	if _, err := tx.Exec(`
		UPDATE collections
		SET slug = ?, name = ?, sort_name = ?, description = ?, cover_path = ?, kind = ?, collapse_on_shelf = ?, auto_created = 0, updated_at = ?
		WHERE id = ?
	`, cur.Slug, cur.Name, cur.SortName, cur.Description, cur.CoverPath, cur.Kind, boolToInt(cur.CollapseOnShelf), cur.UpdatedAt, cur.ID); err != nil {
		return nil, err
	}
	return cur, tx.Commit()
}

func (d *DB) DeleteCollection(slug string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	if err := tx.QueryRow(`SELECT id FROM collections WHERE slug = ?`, slug).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if _, err := tx.Exec(`DELETE FROM collection_items WHERE collection_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM collections WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) AddCollectionItems(collectionID string, bookSlugs, seriesIDs []string) error {
	if collectionID == "" || (len(bookSlugs) == 0 && len(seriesIDs) == 0) {
		return nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var maxPos int
	_ = tx.QueryRow(`SELECT COALESCE(MAX(position), -1) FROM collection_items WHERE collection_id = ?`, collectionID).Scan(&maxPos)
	now := nowUTC()
	for _, sid := range seriesIDs {
		sid = strings.TrimSpace(sid)
		if sid == "" {
			continue
		}
		maxPos++
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO collection_items (collection_id, item_type, item_id, position, added_at)
			VALUES (?, 'series', ?, ?, ?)
		`, collectionID, sid, maxPos, now); err != nil {
			return err
		}
	}
	for _, bs := range bookSlugs {
		bs = strings.TrimSpace(bs)
		if bs == "" {
			continue
		}
		maxPos++
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO collection_items (collection_id, item_type, item_id, position, added_at)
			VALUES (?, 'book', ?, ?, ?)
		`, collectionID, bs, maxPos, now); err != nil {
			return err
		}
	}
	_, _ = tx.Exec(`UPDATE collections SET updated_at = ? WHERE id = ?`, now, collectionID)
	return tx.Commit()
}

func (d *DB) RemoveCollectionItems(collectionID string, bookSlugs, seriesIDs []string) error {
	if collectionID == "" || (len(bookSlugs) == 0 && len(seriesIDs) == 0) {
		return nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, sid := range seriesIDs {
		_, _ = tx.Exec(`DELETE FROM collection_items WHERE collection_id = ? AND item_type = 'series' AND item_id = ?`, collectionID, sid)
	}
	for _, bs := range bookSlugs {
		_, _ = tx.Exec(`DELETE FROM collection_items WHERE collection_id = ? AND item_type = 'book' AND item_id = ?`, collectionID, bs)
	}
	_, _ = tx.Exec(`UPDATE collections SET updated_at = ? WHERE id = ?`, nowUTC(), collectionID)
	return tx.Commit()
}

func (d *DB) ListCollectionItems(collectionID string) ([]CollectionItemRow, error) {
	rows, err := d.sql.Query(`
		SELECT collection_id, item_type, item_id, position, added_at
		FROM collection_items
		WHERE collection_id = ?
		ORDER BY position ASC, added_at ASC
	`, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectionItemRow{}
	for rows.Next() {
		var it CollectionItemRow
		if err := rows.Scan(&it.CollectionID, &it.ItemType, &it.ItemID, &it.Position, &it.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

func (d *DB) ListAllCollectionItems() ([]CollectionItemRow, error) {
	rows, err := d.sql.Query(`
		SELECT collection_id, item_type, item_id, position, added_at
		FROM collection_items
		ORDER BY collection_id ASC, position ASC, added_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectionItemRow{}
	for rows.Next() {
		var it CollectionItemRow
		if err := rows.Scan(&it.CollectionID, &it.ItemType, &it.ItemID, &it.Position, &it.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

// --- Authors CRUD ---

func scanAuthorRow(sc interface{ Scan(...any) error }) (*AuthorRow, error) {
	var a AuthorRow
	if err := sc.Scan(&a.ID, &a.Slug, &a.Name, &a.SortName, &a.NormKey, &a.Bio, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

func (d *DB) ListAuthors() ([]AuthorRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, slug, name, sort_name, norm_key, bio, created_at, updated_at
		FROM authors
		ORDER BY sort_name COLLATE NOCASE ASC, name COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuthorRow{}
	for rows.Next() {
		a, err := scanAuthorRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, nil
}

func (d *DB) GetAuthorBySlug(slug string) (*AuthorRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, bio, created_at, updated_at
		FROM authors WHERE slug = ?
	`, slug)
	a, err := scanAuthorRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return a, err
}

func (d *DB) ListBookAuthorsForBook(bookSlug string) ([]BookAuthorLink, error) {
	rows, err := d.sql.Query(`
		SELECT ba.book_slug, ba.author_id, a.slug, a.name, ba.role, ba.position
		FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id
		WHERE ba.book_slug = ?
		ORDER BY CASE WHEN ba.role = 'author' THEN 0 ELSE 1 END ASC, ba.position ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookAuthorLink{}
	for rows.Next() {
		var l BookAuthorLink
		if err := rows.Scan(&l.BookSlug, &l.AuthorID, &l.AuthorSlug, &l.AuthorName, &l.Role, &l.Position); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func (d *DB) ListAllBookAuthors() ([]BookAuthorLink, error) {
	rows, err := d.sql.Query(`
		SELECT ba.book_slug, ba.author_id, a.slug, a.name, ba.role, ba.position
		FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id
		ORDER BY ba.author_id ASC, ba.position ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookAuthorLink{}
	for rows.Next() {
		var l BookAuthorLink
		if err := rows.Scan(&l.BookSlug, &l.AuthorID, &l.AuthorSlug, &l.AuthorName, &l.Role, &l.Position); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func (d *DB) UpdateAuthor(slug string, name, bio *string) (*AuthorRow, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cur, err := scanAuthorRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, bio, created_at, updated_at
		FROM authors WHERE slug = ?
	`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	nameChanged := false
	if name != nil {
		v := NormalizeAuthorDisplay(*name)
		nk := NormalizeAuthorKey(v)
		if v == "" || nk == "" {
			return nil, fmt.Errorf("author name cannot be empty")
		}
		var conflictSlug string
		if cErr := tx.QueryRow(`SELECT slug FROM authors WHERE norm_key = ? AND id != ?`, nk, cur.ID).Scan(&conflictSlug); cErr == nil && conflictSlug != "" {
			return nil, fmt.Errorf("another author (%q) already uses that name — merge them instead", conflictSlug)
		}
		cur.Name = v
		cur.SortName = AuthorSortName(v)
		cur.NormKey = nk
		cur.Slug = allocUniqueSlugTx(tx, "authors", OrgSlug(v), cur.ID)
		nameChanged = true
	}
	if bio != nil {
		cur.Bio = TruncateRunes(strings.TrimSpace(*bio), 4000)
	}
	cur.UpdatedAt = nowUTC()

	if _, err := tx.Exec(`
		UPDATE authors SET slug = ?, name = ?, sort_name = ?, norm_key = ?, bio = ?, updated_at = ?
		WHERE id = ?
	`, cur.Slug, cur.Name, cur.SortName, cur.NormKey, cur.Bio, cur.UpdatedAt, cur.ID); err != nil {
		return nil, err
	}

	if nameChanged {
		rows, err := tx.Query(`SELECT DISTINCT book_slug FROM book_authors WHERE author_id = ?`, cur.ID)
		if err != nil {
			return nil, err
		}
		var bSlugs []string
		for rows.Next() {
			var bs string
			if rows.Scan(&bs) == nil {
				bSlugs = append(bSlugs, bs)
			}
		}
		rows.Close()
		for _, bs := range bSlugs {
			_ = refreshBookDenormalizedAuthorTx(tx, bs)
			_ = lockBookFieldsTx(tx, bs, []string{"author"}, nil)
		}
	}
	return cur, tx.Commit()
}

func (d *DB) MergeAuthors(targetSlug, sourceSlug string) (*AuthorRow, error) {
	if targetSlug == "" || sourceSlug == "" || targetSlug == sourceSlug {
		return nil, fmt.Errorf("invalid merge slugs")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	target, err := scanAuthorRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, bio, created_at, updated_at
		FROM authors WHERE slug = ?
	`, targetSlug))
	if err != nil {
		return nil, fmt.Errorf("target author %q not found", targetSlug)
	}
	source, err := scanAuthorRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, bio, created_at, updated_at
		FROM authors WHERE slug = ?
	`, sourceSlug))
	if err != nil {
		return nil, fmt.Errorf("source author %q not found", sourceSlug)
	}

	rows, err := tx.Query(`SELECT book_slug, role, position FROM book_authors WHERE author_id = ?`, source.ID)
	if err != nil {
		return nil, err
	}
	type link struct {
		bookSlug string
		role     string
		pos      int
	}
	var links []link
	for rows.Next() {
		var l link
		if rows.Scan(&l.bookSlug, &l.role, &l.pos) == nil {
			links = append(links, l)
		}
	}
	rows.Close()

	for _, l := range links {
		_, _ = tx.Exec(`INSERT OR IGNORE INTO book_authors (book_slug, author_id, role, position) VALUES (?, ?, ?, ?)`,
			l.bookSlug, target.ID, l.role, l.pos)
	}
	_, _ = tx.Exec(`DELETE FROM book_authors WHERE author_id = ?`, source.ID)
	_, _ = tx.Exec(`DELETE FROM authors WHERE id = ?`, source.ID)

	seen := map[string]bool{}
	for _, l := range links {
		if seen[l.bookSlug] {
			continue
		}
		seen[l.bookSlug] = true
		_ = refreshBookDenormalizedAuthorTx(tx, l.bookSlug)
		_ = lockBookFieldsTx(tx, l.bookSlug, []string{"author"}, nil)
	}
	if target.Bio == "" && source.Bio != "" {
		target.Bio = source.Bio
		_, _ = tx.Exec(`UPDATE authors SET bio = ?, updated_at = ? WHERE id = ?`, target.Bio, nowUTC(), target.ID)
	}
	return target, tx.Commit()
}

// SwapAuthorToNarrator fixes a mis-tagged narrator sitting in the Author field (e.g. "David Tennant"),
// moving their name into narrator and replacing Author with replacementAuthor (which may be empty).
func (d *DB) SwapAuthorToNarrator(authorSlug, replacementAuthor string) (int, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	aut, err := scanAuthorRow(tx.QueryRow(`
		SELECT id, slug, name, sort_name, norm_key, bio, created_at, updated_at
		FROM authors WHERE slug = ?
	`, authorSlug))
	if err != nil {
		return 0, fmt.Errorf("author %q not found", authorSlug)
	}

	rows, err := tx.Query(`SELECT DISTINCT book_slug FROM book_authors WHERE author_id = ? AND role = 'author'`, aut.ID)
	if err != nil {
		return 0, err
	}
	var bookSlugs []string
	for rows.Next() {
		var bs string
		if rows.Scan(&bs) == nil {
			bookSlugs = append(bookSlugs, bs)
		}
	}
	rows.Close()

	repl := strings.TrimSpace(replacementAuthor)
	now := nowUTC()
	for _, bs := range bookSlugs {
		_, _ = tx.Exec(`
			UPDATE books
			SET narrator = CASE WHEN narrator = '' THEN ? ELSE narrator END,
			    author = ?,
			    updated_at = ?
			WHERE slug = ?
		`, aut.Name, repl, now, bs)
		if err := syncBookAuthorsTx(tx, bs, repl); err != nil {
			return 0, err
		}
		_ = lockBookFieldsTx(tx, bs, []string{"author", "narrator"}, nil)
	}
	pruneEmptyAuthorsTx(tx)
	return len(bookSlugs), tx.Commit()
}
