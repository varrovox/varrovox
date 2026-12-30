package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type compactBook struct {
	Slug             string   `json:"slug"`
	Title            string   `json:"title"`
	Subtitle         string   `json:"subtitle,omitempty"`
	Author           string   `json:"author"`
	Narrator         string   `json:"narrator,omitempty"`
	Series           string   `json:"series,omitempty"`
	SeriesSlug       string   `json:"series_slug,omitempty"`
	SeriesIndex      float64  `json:"series_index,omitempty"`
	Year             int      `json:"year,omitempty"`
	Genre            string   `json:"genre,omitempty"`
	Genres           []string `json:"genres,omitempty"`
	AudioSource      string   `json:"audio_source"`
	Origin           string   `json:"origin,omitempty"`
	HasEPUB          bool     `json:"has_epub"`
	EpubExtracted    bool     `json:"epub_extracted"`
	HasExternalAudio bool     `json:"has_external_audio,omitempty"`
	HasAlignment     bool     `json:"has_alignment"`
	ChapterCount     int      `json:"chapter_count"`
	RenderedChapters int      `json:"rendered_chapters"`
	TotalDurationMS  int64    `json:"total_duration_ms,omitempty"`
	ScanUnknowns     int      `json:"scan_unknowns,omitempty"`
	Tags             []string `json:"tags"`
	Missing          bool     `json:"missing,omitempty"`
	AddedAt          string   `json:"added_at,omitempty"`
	UpdatedAt        string   `json:"updated_at,omitempty"`
}

func derivedAudioState(b model.BookRow) string {
	if b.AudioSource == "imported" {
		return "imported"
	}
	if b.RenderedChapters == 0 && !b.HasAlignment && !b.HasExternalAudio {
		return "none"
	}
	return "tts"
}

func toCompactBook(b model.BookRow) compactBook {
	tags := b.Tags
	if tags == nil {
		tags = []string{}
	}
	return compactBook{
		Slug:             b.Slug,
		Title:            b.Title,
		Subtitle:         b.Subtitle,
		Author:           b.Author,
		Narrator:         b.Narrator,
		Series:           b.Series,
		SeriesSlug:       b.SeriesSlug,
		SeriesIndex:      b.SeriesIndex,
		Year:             b.Year,
		Genre:            b.Genre,
		Genres:           textnorm.ParseGenres(b.Genre),
		AudioSource:      derivedAudioState(b),
		Origin:           b.Origin,
		HasEPUB:          b.HasEPUB,
		EpubExtracted:    b.EpubExtracted,
		HasExternalAudio: b.HasExternalAudio,
		HasAlignment:     b.HasAlignment,
		ChapterCount:     b.ChapterCount,
		RenderedChapters: b.RenderedChapters,
		TotalDurationMS:  b.TotalDurationMS,
		ScanUnknowns:     b.ScanUnknowns,
		Tags:             tags,
		Missing:          b.Missing,
		AddedAt:          b.AddedAt,
		UpdatedAt:        b.UpdatedAt,
	}
}

func (a *App) cmdBooks(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printBooksHelp()
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing books subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdBooksList(ctx, rest)
	case "get":
		return a.cmdBooksGet(ctx, rest)
	case "import":
		return a.cmdBooksImport(ctx, rest)
	case "import-audio":
		return a.cmdBooksImportAudio(ctx, rest)
	case "prepare":
		return a.cmdBooksPrepare(ctx, rest)
	case "update":
		return a.cmdBooksUpdate(ctx, rest)
	case "set-series":
		return a.cmdBooksSetSeries(ctx, rest)
	case "bulk":
		return a.cmdBooksBulk(ctx, rest)
	case "link":
		return a.cmdBooksLink(ctx, rest)
	case "unlink":
		return a.cmdBooksUnlink(ctx, rest)
	case "hide":
		return a.cmdBooksHide(ctx, rest, true)
	case "unhide":
		return a.cmdBooksHide(ctx, rest, false)
	case "delete":
		return a.cmdBooksDelete(ctx, rest)
	case "sync":
		return a.cmdBooksSync(ctx, rest)
	case "cover":
		return a.cmdBooksCover(ctx, rest)
	case "fetch-summary":
		return a.cmdBooksFetchSummary(ctx, rest)
	case "annotations":
		return a.cmdBooksAnnotations(ctx, rest)
	default:
		if a.Global.Help {
			a.printBooksHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown books subcommand %q", sub)}
	}
}

func (a *App) printBooksHelp() {
	fmt.Fprint(a.Out, `Usage: vv books <subcommand> [flags] [args]

Subcommands:
  list           List and filter books in the library
  get <slug>     Show full details for a book
  import         Upload and extract an ebook, document, or PDF file
  import-audio   Chunked upload and import of audiobook (or paired ebook + audio) files
  prepare        Extract an external EPUB so scripts/lexicons/TTS are available
  update         Update book metadata, voice, speed, tags, or lexicons
  set-series     Assign or clear a book's series membership
  bulk           Bulk-organize multiple books (series, collections, author, genre, tags, hide/unhide)
  link           Link an EPUB book and an audio-only book together
  unlink         Unlink a paired book back into separate entries
  hide / unhide  Hide or unhide a book from shelves
  delete         Delete a managed book (or hide & clear sidecar for external books)
  sync           Rescan managed books directory and trigger external library sync
  cover          Upload a local cover image or set a cover URL
  fetch-summary  Fetch and save a synopsis from external metadata providers
  annotations    List highlights/bookmarks/flags (or export Markdown with --export-md)
`)
}

func (a *App) cmdBooksList(ctx context.Context, args []string) error {
	fs := NewFlagSet("books list")
	var query, author, series, genre, tag, audioSource, sortBy string
	var unassigned, noGenre, needsAudio, readyOnly, extractedOnly, missingOnly, full bool
	var limit int
	fs.String(&query, "query", "q", "", "Substring match across slug, title, author, series, narrator, genre, isbn, tags")
	fs.String(&author, "author", "", "", "Filter by author substring (case-insensitive)")
	fs.String(&series, "series", "", "", "Filter by series name or slug")
	fs.String(&genre, "genre", "", "", "Filter by exact genre (case-insensitive)")
	fs.Bool(&noGenre, "no-genre", "", false, "Only books without a genre")
	fs.String(&tag, "tag", "", "", "Filter by exact tag (case-insensitive)")
	fs.String(&audioSource, "audio-source", "", "", "Filter by audio state: tts | imported | none")
	fs.Bool(&unassigned, "unassigned", "", false, "Only books not assigned to any series")
	fs.Bool(&needsAudio, "needs-audio", "", false, "Only TTS-eligible EPUBs with unrendered chapters")
	fs.Bool(&readyOnly, "ready", "", false, "Only Ready-to-sync books (EPUB + external audiobook, not yet aligned)")
	fs.Bool(&extractedOnly, "extracted", "", false, "Only books with extracted EPUB scripts")
	fs.Bool(&missingOnly, "missing", "", false, "Only books flagged as missing on disk")
	fs.String(&sortBy, "sort", "", "title", "Sort by: title | author | added | updated")
	fs.Int(&limit, "limit", "n", 0, "Maximum number of books to return (0 = all)")
	fs.Bool(&full, "full", "", false, "Emit full raw BookRow fields instead of compact summaries")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books list [flags]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var resp struct {
		Books []model.BookRow `json:"books"`
	}
	endpoint := "/api/books"
	if missingOnly {
		endpoint = "/api/books?include_missing=1"
	}
	if err := c.DoJSON(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return err
	}

	ql := strings.ToLower(strings.TrimSpace(query))
	al := strings.ToLower(strings.TrimSpace(author))
	sl := strings.ToLower(strings.TrimSpace(series))
	gl := strings.TrimSpace(genre)
	tl := strings.ToLower(strings.TrimSpace(tag))
	asl := strings.ToLower(strings.TrimSpace(audioSource))

	filtered := make([]model.BookRow, 0, len(resp.Books))
	for _, b := range resp.Books {
		if ql != "" {
			hay := strings.ToLower(strings.Join([]string{
				b.Slug, b.Title, b.Subtitle, b.Author, b.Series, b.SeriesSlug, b.Narrator, b.Genre, strings.Join(textnorm.ParseGenres(b.Genre), " "), b.ISBN, strings.Join(b.Tags, " "),
			}, " "))
			if !strings.Contains(hay, ql) {
				continue
			}
		}
		if al != "" && !strings.Contains(strings.ToLower(b.Author), al) {
			continue
		}
		if sl != "" && !strings.Contains(strings.ToLower(b.Series), sl) && strings.ToLower(b.SeriesSlug) != sl {
			continue
		}
		if noGenre && !textnorm.IsJunkGenre(b.Genre) {
			continue
		}
		if gl != "" && !textnorm.BookMatchesGenre(b.Genre, gl) {
			continue
		}
		if tl != "" {
			hasTag := false
			for _, bt := range b.Tags {
				if strings.EqualFold(strings.TrimSpace(bt), tl) {
					hasTag = true
					break
				}
			}
			if !hasTag {
				continue
			}
		}
		if unassigned && strings.TrimSpace(b.Series) != "" {
			continue
		}
		if asl != "" && derivedAudioState(b) != asl {
			continue
		}
		if needsAudio {
			if !b.HasEPUB || b.AudioSource == "imported" {
				continue
			}
			if b.ChapterCount > 0 && b.RenderedChapters >= b.ChapterCount {
				continue
			}
		}
		if readyOnly && !model.IsBookReadyToSync(b) {
			continue
		}
		if extractedOnly && !b.EpubExtracted {
			continue
		}
		if missingOnly && !b.Missing {
			continue
		}
		filtered = append(filtered, b)
	}

	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "author":
		sort.Slice(filtered, func(i, j int) bool {
			if !strings.EqualFold(filtered[i].Author, filtered[j].Author) {
				return strings.ToLower(filtered[i].Author) < strings.ToLower(filtered[j].Author)
			}
			return strings.ToLower(filtered[i].Title) < strings.ToLower(filtered[j].Title)
		})
	case "added":
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].AddedAt > filtered[j].AddedAt })
	case "updated":
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].UpdatedAt > filtered[j].UpdatedAt })
	default:
		sort.Slice(filtered, func(i, j int) bool { return strings.ToLower(filtered[i].Title) < strings.ToLower(filtered[j].Title) })
	}

	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}

	var payload any
	if full {
		payload = filtered
	} else {
		compact := make([]compactBook, 0, len(filtered))
		for _, b := range filtered {
			compact = append(compact, toCompactBook(b))
		}
		payload = compact
	}
	return a.emit(payload, func() error {
		rows := make([][]string, 0, len(filtered))
		for _, b := range filtered {
			ser := b.Series
			if ser != "" && b.SeriesIndex > 0 {
				ser = fmt.Sprintf("%s #%g", ser, b.SeriesIndex)
			}
			audio := derivedAudioState(b)
			if audio == "tts" && b.ChapterCount > 0 {
				audio = fmt.Sprintf("tts %d/%d", b.RenderedChapters, b.ChapterCount)
			}
			rows = append(rows, []string{
				b.Slug,
				truncate(b.Title, 36),
				truncate(b.Author, 24),
				truncate(ser, 24),
				audio,
				fmtDurationShort(b.TotalDurationMS),
			})
		}
		return a.emitTable([]string{"SLUG", "TITLE", "AUTHOR", "SERIES", "AUDIO", "LENGTH"}, rows)
	})
}

func (a *App) cmdBooksGet(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv books get <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv books get <slug>"}
	}
	slug := args[0]
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var detail map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(slug), nil, &detail); err != nil {
		return err
	}
	return a.emit(detail, func() error {
		sum, _ := detail["summary"].(map[string]any)
		str := func(k string) string {
			v, _ := sum[k].(string)
			return v
		}
		return a.emitKV([][2]string{
			{"Slug", str("slug")},
			{"Title", str("title")},
			{"Author", str("author")},
			{"Narrator", str("narrator")},
			{"Series", str("series")},
			{"Voice", str("voice")},
			{"Audio source", str("audio_source")},
			{"Origin", str("origin")},
		})
	})
}

func (a *App) cmdBooksImport(ctx context.Context, args []string) error {
	fs := NewFlagSet("books import")
	var slug string
	var wait bool
	fs.String(&slug, "slug", "", "", "Optional book slug override")
	fs.Bool(&wait, "wait", "", false, "Wait for extraction job to finish")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books import <ebook-path> [--slug <slug>] [--wait]\n\nSupported formats: %s\n\nFlags:\n%s", fsutil.SupportedUploadEbookHint, fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv books import <ebook-path>"}
	}
	fields := map[string]string{}
	if slug != "" {
		fields["slug"] = slug
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/import", map[string]any{"file": pos[0], "fields": fields})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var job model.JobRow
	if err := c.UploadMultipartFile(ctx, "/api/books/import", "file", pos[0], fields, &job); err != nil {
		return err
	}
	return a.handleMaybeWaitJob(ctx, c, &job, wait)
}

func (a *App) cmdBooksImportAudio(ctx context.Context, args []string) error {
	fs := NewFlagSet("books import-audio")
	var slug, title, author, narrator string
	var force, wait bool
	fs.String(&slug, "slug", "", "", "Optional book slug override")
	fs.String(&title, "title", "", "", "Optional book title override")
	fs.String(&author, "author", "", "", "Optional author override")
	fs.String(&narrator, "narrator", "", "", "Optional narrator override")
	fs.Bool(&force, "force", "", false, "Overwrite existing book directory if slug exists")
	fs.Bool(&wait, "wait", "", false, "Wait for import/alignment job to finish")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books import-audio <file...> [--slug --title --author --narrator --force --wait]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	files := fs.Args()
	if len(files) == 0 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv books import-audio <file...>"}
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/import-audio", map[string]any{
			"files":    files,
			"slug":     slug,
			"title":    title,
			"author":   author,
			"narrator": narrator,
			"force":    force,
		})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	uploadID, err := c.UploadChunkedSession(ctx, files)
	if err != nil {
		return err
	}
	req := map[string]any{
		"upload_id": uploadID,
		"slug":      slug,
		"title":     title,
		"author":    author,
		"narrator":  narrator,
		"force":     force,
	}
	var job model.JobRow
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/import-audio", req, &job); err != nil {
		_ = c.DoJSON(context.Background(), http.MethodDelete, "/api/uploads/"+url.PathEscape(uploadID), nil, nil)
		return err
	}
	return a.handleMaybeWaitJob(ctx, c, &job, wait)
}

func (a *App) cmdBooksPrepare(ctx context.Context, args []string) error {
	fs := NewFlagSet("books prepare")
	var wait bool
	fs.Bool(&wait, "wait", "", false, "Wait for preparation job to finish")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books prepare <slug> [--wait]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv books prepare <slug>"}
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/prepare", nil)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res struct {
		Ready bool       `json:"ready"`
		Slug  string     `json:"slug"`
		Job   *model.JobRow `json:"job"`
	}
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/prepare", nil, &res); err != nil {
		return err
	}
	if res.Ready || res.Job == nil {
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "Book %s is ready.\n", pos[0])
			return nil
		})
	}
	return a.handleMaybeWaitJob(ctx, c, res.Job, wait)
}

func (a *App) cmdBooksUpdate(ctx context.Context, args []string) error {
	fs := NewFlagSet("books update")
	var title, subtitle, author, narrator, series, genre, isbn, description, voice, lang string
	var tagsCSV, lexiconsCSV, unlockCSV string
	var addTags, removeTags []string
	var seriesIndex, speed float64
	var year int
	var clearSeries bool
	fs.String(&title, "title", "", "", "Set title")
	fs.String(&subtitle, "subtitle", "", "", "Set subtitle")
	fs.String(&author, "author", "", "", "Set author")
	fs.String(&narrator, "narrator", "", "", "Set narrator")
	fs.String(&series, "series", "", "", "Set series name")
	fs.Float(&seriesIndex, "series-index", "", 0, "Set series index/number")
	fs.Bool(&clearSeries, "clear-series", "", false, "Remove from series")
	fs.Int(&year, "year", "", 0, "Set publication year")
	fs.String(&genre, "genre", "", "", "Set genre")
	fs.String(&isbn, "isbn", "", "", "Set ISBN")
	fs.String(&description, "description", "", "", "Set book description/summary")
	fs.String(&voice, "voice", "", "", "Set Kokoro voice ID or blend (e.g. bm_lewis)")
	fs.String(&lang, "lang", "", "", "Set Kokoro language code (e.g. a, b)")
	fs.Float(&speed, "speed", "", 0, "Set playback/render speed (0.5..2.0)")
	fs.String(&tagsCSV, "tags", "", "", "Replace all tags (comma-separated; empty string clears)")
	fs.StringSlice(&addTags, "add-tag", "", "Add tag (repeatable)")
	fs.StringSlice(&removeTags, "remove-tag", "", "Remove tag (repeatable)")
	fs.String(&lexiconsCSV, "lexicons", "", "", "Replace shared lexicon names (comma-separated)")
	fs.String(&unlockCSV, "unlock", "", "", "Unlock manually locked metadata fields (comma-separated)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books update <slug> [flags]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv books update <slug> [flags]"}
	}
	slug := pos[0]
	if fs.Changed("tags") && (len(addTags) > 0 || len(removeTags) > 0) {
		return &CLIError{Code: ExitUsage, Message: "cannot combine --tags with --add-tag or --remove-tag"}
	}

	c, _, err := a.client()
	if err != nil {
		return err
	}

	var patch model.BookConfigPatch
	if fs.Changed("title") {
		patch.Title = &title
	}
	if fs.Changed("subtitle") {
		patch.Subtitle = &subtitle
	}
	if fs.Changed("author") {
		patch.Author = &author
	}
	if fs.Changed("narrator") {
		patch.Narrator = &narrator
	}
	if fs.Changed("series") {
		patch.Series = &series
	}
	if fs.Changed("series-index") {
		patch.SeriesIndex = &seriesIndex
	}
	if clearSeries {
		patch.ClearSeries = true
	}
	if fs.Changed("year") {
		patch.Year = &year
	}
	if fs.Changed("genre") {
		patch.Genre = &genre
	}
	if fs.Changed("isbn") {
		patch.ISBN = &isbn
	}
	if fs.Changed("description") {
		patch.Description = &description
	}
	if fs.Changed("voice") {
		patch.Voice = &voice
	}
	if fs.Changed("lang") {
		patch.Lang = &lang
	}
	if fs.Changed("speed") {
		patch.Speed = &speed
	}
	if fs.Changed("lexicons") {
		lex := parseCSV(lexiconsCSV)
		if lex == nil {
			lex = []string{}
		}
		patch.Lexicons = &lex
	}
	if fs.Changed("unlock") {
		patch.UnlockFields = parseCSV(unlockCSV)
	}
	if fs.Changed("tags") {
		tags := parseCSV(tagsCSV)
		if tags == nil {
			tags = []string{}
		}
		patch.Tags = &tags
	} else if len(addTags) > 0 || len(removeTags) > 0 {
		var cur struct {
			Summary model.BookRow `json:"summary"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(slug), nil, &cur); err != nil {
			return err
		}
		tags := mergeTags(cur.Summary.Tags, addTags, removeTags)
		patch.Tags = &tags
	}

	if a.Global.DryRun {
		return a.emitJSON(map[string]any{
			"dry_run": true,
			"method":  http.MethodPatch,
			"path":    "/api/books/" + url.PathEscape(slug) + "/config",
			"patch":   patch,
		})
	}
	var updated map[string]any
	if err := c.DoJSON(ctx, http.MethodPatch, "/api/books/"+url.PathEscape(slug)+"/config", patch, &updated); err != nil {
		return err
	}
	return a.emit(updated, func() error {
		fmt.Fprintf(a.Out, "Updated %s\n", slug)
		return nil
	})
}

func mergeTags(existing, add, remove []string) []string {
	rm := map[string]bool{}
	for _, r := range remove {
		for _, part := range parseCSV(r) {
			rm[strings.ToLower(part)] = true
		}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, t := range existing {
		tl := strings.ToLower(strings.TrimSpace(t))
		if tl == "" || rm[tl] || seen[tl] {
			continue
		}
		seen[tl] = true
		out = append(out, strings.TrimSpace(t))
	}
	for _, raw := range add {
		for _, part := range parseCSV(raw) {
			tl := strings.ToLower(part)
			if rm[tl] || seen[tl] {
				continue
			}
			seen[tl] = true
			out = append(out, part)
		}
	}
	return out
}

func (a *App) cmdBooksSetSeries(ctx context.Context, args []string) error {
	fs := NewFlagSet("books set-series")
	var seriesName, seriesSlug, seqLabel string
	var seq float64
	var clear bool
	fs.String(&seriesName, "series", "", "", "Series name")
	fs.String(&seriesSlug, "series-slug", "", "", "Existing series slug")
	fs.Float(&seq, "index", "", 0, "Book sequence number in series")
	fs.String(&seqLabel, "label", "", "", "Optional sequence display label (e.g. 'Book 1.5')")
	fs.Bool(&clear, "clear", "", false, "Clear all series memberships for this book")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books set-series <slug> (--series <name> [--index N] | --clear) [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv books set-series <slug> [flags]"}
	}
	slug := pos[0]
	var entries []model.BookSeriesInput
	if clear {
		entries = []model.BookSeriesInput{}
	} else {
		if seriesName == "" && seriesSlug == "" {
			return &CLIError{Code: ExitUsage, Message: "specify --series <name>, --series-slug <slug>, or --clear"}
		}
		entries = []model.BookSeriesInput{{
			SeriesName:    seriesName,
			SeriesSlug:    seriesSlug,
			Sequence:      seq,
			SequenceLabel: seqLabel,
			IsPrimary:     true,
		}}
	}
	req := map[string]any{"series": entries}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "slug": slug, "payload": req})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPut, "/api/books/"+url.PathEscape(slug)+"/series", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated series for %s\n", slug)
		return nil
	})
}

func (a *App) cmdBooksBulk(ctx context.Context, args []string) error {
	fs := NewFlagSet("books bulk")
	var slugsCSV, seriesName, addColl, rmColl, author, narrator, genre string
	var addGenres, removeGenres, addTags, removeTags []string
	var autoNumber, clearSeries, clearGenre, swapAN, hide, unhide bool
	var startIndex float64
	fs.String(&slugsCSV, "slugs", "", "", "Comma-separated book slugs (required)")
	fs.String(&seriesName, "series", "", "", "Assign books to series name")
	fs.Bool(&autoNumber, "auto-number", "", false, "Auto-number books sequentially when setting --series")
	fs.Float(&startIndex, "start-index", "", 1, "Starting index for --auto-number")
	fs.Bool(&clearSeries, "clear-series", "", false, "Clear series assignment")
	fs.String(&addColl, "add-collection", "", "", "Add books to collection slug")
	fs.String(&rmColl, "remove-collection", "", "", "Remove books from collection slug")
	fs.String(&author, "author", "", "", "Set author name")
	fs.String(&narrator, "narrator", "", "", "Set narrator name (with --author)")
	fs.Bool(&swapAN, "swap-author-narrator", "", false, "Swap author and narrator fields")
	fs.String(&genre, "genre", "", "", "Replace genre (comma-separated for multiple)")
	fs.StringSlice(&addGenres, "add-genre", "", "Add genre (repeatable)")
	fs.StringSlice(&removeGenres, "remove-genre", "", "Remove genre (repeatable)")
	fs.Bool(&clearGenre, "clear-genre", "", false, "Clear genre")
	fs.StringSlice(&addTags, "add-tag", "", "Add tag (repeatable)")
	fs.StringSlice(&removeTags, "remove-tag", "", "Remove tag (repeatable)")
	fs.Bool(&hide, "hide", "", false, "Hide books from shelves")
	fs.Bool(&unhide, "unhide", "", false, "Unhide books")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books bulk --slugs a,b <one action flag> [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	slugs := parseCSV(slugsCSV)
	if len(slugs) == 0 {
		return &CLIError{Code: ExitUsage, Message: "--slugs is required"}
	}

	actions := 0
	var action string
	payload := map[string]any{"slugs": slugs}
	if fs.Changed("series") {
		actions++
		action = "set_series"
		payload["series_name"] = seriesName
		payload["auto_number"] = autoNumber
		payload["start_index"] = startIndex
	}
	if clearSeries {
		actions++
		action = "clear_series"
	}
	if addColl != "" {
		actions++
		action = "add_collection"
		payload["collection_slug"] = addColl
	}
	if rmColl != "" {
		actions++
		action = "remove_collection"
		payload["collection_slug"] = rmColl
	}
	if fs.Changed("author") || fs.Changed("narrator") {
		actions++
		action = "set_author"
		payload["author"] = author
		payload["narrator"] = narrator
	}
	if swapAN {
		actions++
		action = "swap_author_narrator"
	}
	if fs.Changed("genre") {
		actions++
		action = "set_genre"
		payload["genre"] = genre
	}
	if len(addGenres) > 0 {
		actions++
		action = "add_genres"
		var flat []string
		for _, g := range addGenres {
			flat = append(flat, parseCSV(g)...)
		}
		payload["genres"] = flat
	}
	if len(removeGenres) > 0 {
		actions++
		action = "remove_genres"
		var flat []string
		for _, g := range removeGenres {
			flat = append(flat, parseCSV(g)...)
		}
		payload["genres"] = flat
	}
	if clearGenre {
		actions++
		action = "clear_genre"
	}
	if len(addTags) > 0 {
		actions++
		action = "add_tags"
		var flat []string
		for _, t := range addTags {
			flat = append(flat, parseCSV(t)...)
		}
		payload["tags"] = flat
	}
	if len(removeTags) > 0 {
		actions++
		action = "remove_tags"
		var flat []string
		for _, t := range removeTags {
			flat = append(flat, parseCSV(t)...)
		}
		payload["tags"] = flat
	}
	if hide {
		actions++
		action = "hide"
	}
	if unhide {
		actions++
		action = "unhide"
	}
	if actions != 1 {
		return &CLIError{Code: ExitUsage, Message: "specify exactly one bulk action flag"}
	}
	payload["action"] = action

	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "payload": payload})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	if action == "hide" || action == "unhide" {
		updated := 0
		for _, s := range slugs {
			if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(s)+"/"+action, nil, nil); err != nil {
				return err
			}
			updated++
		}
		res := map[string]any{"ok": true, "action": action, "updated": updated}
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "%s applied to %d book(s)\n", action, updated)
			return nil
		})
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/bulk", payload, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Bulk %s completed for %d book(s)\n", action, len(slugs))
		return nil
	})
}

func (a *App) cmdBooksLink(ctx context.Context, args []string) error {
	fs := NewFlagSet("books link")
	var audioSlug, epubSlug string
	fs.String(&audioSlug, "audio", "", "", "Explicit audio-only book slug")
	fs.String(&epubSlug, "epub", "", "", "Explicit EPUB book slug")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books link <slug> <target-slug> [--audio <slug> | --epub <slug>]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var primarySlug string
	req := map[string]string{}
	switch {
	case len(pos) == 1 && audioSlug != "":
		primarySlug = pos[0]
		req["audio_slug"] = audioSlug
	case len(pos) == 1 && epubSlug != "":
		primarySlug = pos[0]
		req["epub_slug"] = epubSlug
	case len(pos) == 2:
		// Auto-detect which book is EPUB vs audio-only.
		var d1, d2 struct {
			Summary model.BookRow `json:"summary"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(pos[0]), nil, &d1); err != nil {
			return err
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(pos[1]), nil, &d2); err != nil {
			return err
		}
		if d1.Summary.HasEPUB && !d2.Summary.HasEPUB {
			primarySlug = pos[0]
			req["audio_slug"] = pos[1]
		} else if !d1.Summary.HasEPUB && d2.Summary.HasEPUB {
			primarySlug = pos[1]
			req["audio_slug"] = pos[0]
		} else {
			primarySlug = pos[0]
			req["audio_slug"] = pos[1]
		}
	default:
		return &CLIError{Code: ExitUsage, Message: "usage: vv books link <slug> <target-slug>"}
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(primarySlug)+"/link", req)
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(primarySlug)+"/link", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Linked %s\n", primarySlug)
		return nil
	})
}

func (a *App) cmdBooksUnlink(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv books unlink <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv books unlink <slug>"}
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(args[0])+"/unlink", nil)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(args[0])+"/unlink", nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Unlinked %s\n", args[0])
		return nil
	})
}

func (a *App) cmdBooksHide(ctx context.Context, args []string, hide bool) error {
	verb := "hide"
	if !hide {
		verb = "unhide"
	}
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintf(a.Out, "Usage: vv books %s <slug>\n", verb)
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("usage: vv books %s <slug>", verb)}
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(args[0])+"/"+verb, nil)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(args[0])+"/"+verb, nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "%s: %s\n", verb, args[0])
		return nil
	})
}

func (a *App) cmdBooksDelete(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv books delete <slug> [--dry-run]")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv books delete <slug>"}
	}
	slug := args[0]
	c, _, err := a.client()
	if err != nil {
		return err
	}
	if a.Global.DryRun {
		var cur struct {
			Summary model.BookRow `json:"summary"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(slug), nil, &cur); err != nil {
			return err
		}
		effect := "permanently delete managed book directory and DB row"
		if cur.Summary.Origin == "external" {
			effect = "hide external book and delete Varrovox sidecar state (source files on disk remain untouched)"
		}
		return a.emitJSON(map[string]any{
			"dry_run": true,
			"slug":    slug,
			"title":   cur.Summary.Title,
			"origin":  cur.Summary.Origin,
			"effect":  effect,
		})
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodDelete, "/api/books/"+url.PathEscape(slug), nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Deleted %s\n", slug)
		return nil
	})
}

func (a *App) cmdBooksSync(ctx context.Context, args []string) error {
	fs := NewFlagSet("books sync")
	var full bool
	fs.Bool(&full, "full", "", false, "Emit full books list instead of count summary")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books sync [--full]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/sync", nil)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res struct {
		Books []model.BookRow `json:"books"`
	}
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/sync", nil, &res); err != nil {
		return err
	}
	if full {
		return a.emitJSON(res.Books)
	}
	summary := map[string]any{"ok": true, "book_count": len(res.Books)}
	return a.emit(summary, func() error {
		fmt.Fprintf(a.Out, "Synced library (%d books)\n", len(res.Books))
		return nil
	})
}

func (a *App) cmdBooksCover(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 2 {
		fmt.Fprintln(a.Out, "Usage: vv books cover <slug> (<image-path> | <https://...>)")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv books cover <slug> (<image-path> | <url>)"}
	}
	slug, src := args[0], args[1]
	p := "/api/books/" + url.PathEscape(slug) + "/cover"
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, p, map[string]string{"source": src})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		if err := c.DoJSON(ctx, http.MethodPost, p, map[string]string{"url": src}, &res); err != nil {
			return err
		}
	} else {
		if err := c.UploadMultipartFile(ctx, p, "file", src, nil, &res); err != nil {
			return err
		}
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated cover for %s\n", slug)
		return nil
	})
}

func (a *App) cmdBooksFetchSummary(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv books fetch-summary <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv books fetch-summary <slug>"}
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(args[0])+"/fetch-summary", nil)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(args[0])+"/fetch-summary", nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

func (a *App) cmdBooksAnnotations(ctx context.Context, args []string) error {
	fs := NewFlagSet("books annotations")
	var exportMD bool
	fs.Bool(&exportMD, "export-md", "", false, "Output raw Markdown export")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv books annotations <slug> [--export-md]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv books annotations <slug> [--export-md]"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	if exportMD {
		raw, _, _, err := c.DoRaw(ctx, http.MethodGet, "/api/books/"+url.PathEscape(pos[0])+"/annotations.md", nil, "", nil)
		if err != nil {
			return err
		}
		return writeRaw(a.Out, raw)
	}
	var res struct {
		Annotations []model.AnnotationRow `json:"annotations"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(pos[0])+"/annotations", nil, &res); err != nil {
		return err
	}
	return a.emit(res.Annotations, func() error {
		rows := make([][]string, 0, len(res.Annotations))
		for _, an := range res.Annotations {
			rows = append(rows, []string{an.ID, an.Kind, an.ChapterFile, an.SentenceID, truncate(an.Note, 40)})
		}
		return a.emitTable([]string{"ID", "KIND", "CHAPTER", "SEGMENT", "NOTE"}, rows)
	})
}
