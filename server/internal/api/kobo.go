package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
)

var koboUUIDNamespace = uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")

func koboBookID(slug string) string {
	return uuid.NewSHA1(koboUUIDNamespace, []byte("varrovox:"+slug)).String()
}

func legacyKoboBookID(slug string) string {
	return uuid.NewSHA1(koboUUIDNamespace, []byte("e2a:"+slug)).String()
}

func (s *Server) authKobo(w http.ResponseWriter, r *http.Request) (auth.User, string, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.checkAuthRateLimit(w, r) {
		return auth.User{}, "", false
	}
	token := strings.TrimSpace(r.PathValue("token"))
	u, ok := s.authBySyncToken(token)
	if !ok {
		s.recordAuthFailure(r)
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("invalid kobo sync token"))
		return auth.User{}, "", false
	}
	return u, token, true
}

func (s *Server) findBookByKoboID(u auth.User, bookID string) (*db.BookRow, error) {
	books, err := s.visibleBooksForUser(u)
	if err != nil {
		return nil, err
	}
	for i := range books {
		if books[i].Slug == bookID || strings.EqualFold(koboBookID(books[i].Slug), bookID) || strings.EqualFold(legacyKoboBookID(books[i].Slug), bookID) {
			return &books[i], nil
		}
	}
	return nil, nil
}

func (s *Server) handleKoboInit(w http.ResponseWriter, r *http.Request) {
	_, token, ok := s.authKobo(w, r)
	if !ok {
		return
	}
	origin := s.requestOrigin(r)
	base := origin + "/kobo/" + token
	writeJSON(w, http.StatusOK, map[string]any{
		"Resources": map[string]any{
			"image_host":                 origin,
			"image_url_template":         base + "/cover/{ImageId}/{width}/{height}/false/image.jpg",
			"image_url_quality_template": base + "/cover/{ImageId}/{width}/{height}/{Quality}/{IsGreyscale}/image.jpg",
			"library_sync":               base + "/v1/library/sync",
			"library_metadata":           base + "/v1/library/{Ids}/metadata",
			"reading_state":              base + "/v1/library/{Ids}/state",
			"user_profile":               base + "/v1/user/profile",
			"user_wishlist":              base + "/v1/user/wishlist",
			"user_recommendations":       base + "/v1/user/recommendations",
			"user_loyalty_benefits":      base + "/v1/user/loyalty/benefits",
			"analytics_event":            base + "/v1/analytics/event",
			"get_tests_request":          base + "/v1/analytics/gettests",
			"deals":                      base + "/v1/deals",
		},
	})
}

func (s *Server) koboBookMetadata(r *http.Request, token string, b db.BookRow) map[string]any {
	id := koboBookID(b.Slug)
	origin := s.requestOrigin(r)
	base := origin + "/kobo/" + token
	slugEsc := url.PathEscape(b.Slug)

	var fileSize int64
	if epubPath, err := s.Lib.ResolveOriginalEPUB(b.Slug); err == nil {
		if st, err := os.Stat(epubPath); err == nil {
			fileSize = st.Size()
		}
	} else if srcPath, err := s.Lib.ResolveSourceEbook(b.Slug); err == nil {
		if st, err := os.Stat(srcPath); err == nil {
			fileSize = st.Size()
		}
	}

	author := b.Author
	if author == "" {
		author = "Unknown"
	}
	pubDate := "2000-01-01T00:00:00Z"
	if b.Year > 0 {
		pubDate = fmt.Sprintf("%04d-01-01T00:00:00Z", b.Year)
	}
	coverID := ""
	if b.CoverPath != "" {
		coverID = b.Slug
	}

	return map[string]any{
		"Categories":      []string{"00000000-0000-0000-0000-000000000001"},
		"ContributorRoles": []map[string]any{{"Name": author}},
		"Contributors":    []string{author},
		"CoverImageId":    coverID,
		"CrossRevisionId": id,
		"CurrentDisplayPrice": map[string]any{
			"CurrencyCode": "USD",
			"TotalAmount":  0,
		},
		"CurrentLoveDisplayPrice": map[string]any{
			"TotalAmount": 0,
		},
		"Description":     b.Subtitle,
		"DownloadUrls": []map[string]any{
			{
				"DrmType":  "None",
				"Format":   "EPUB3",
				"Platform": "Generic",
				"Size":     fileSize,
				"Url":      fmt.Sprintf("%s/download/%s.epub", base, slugEsc),
			},
		},
		"EntitlementId":            id,
		"ExternalIds":              []string{},
		"Genre":                    b.Genre,
		"IsEligibleForKoboLove":    false,
		"IsInternetArchive":        false,
		"IsPreOrder":               false,
		"IsSocialEnabled":          false,
		"Language":                 "en",
		"PhoneticPronunciations":   map[string]any{},
		"PublicationDate":          pubDate,
		"Publisher":                map[string]any{"Imprint": "", "Name": "Varrovox"},
		"RevisionId":               id,
		"Title":                    b.Title,
		"WorkId":                   id,
	}
}

func koboReadingState(b db.BookRow, p *db.ProgressRow) map[string]any {
	id := koboBookID(b.Slug)
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")
	lastMod := now
	status := "ReadyToRead"
	pct := 0
	var location map[string]any

	if p != nil {
		if p.UpdatedAt != "" {
			if t, err := time.Parse(time.RFC3339Nano, p.UpdatedAt); err == nil {
				lastMod = t.UTC().Format("2006-01-02T15:04:05.0000000Z")
			}
		}
		pctFloat := db.ProgressToPercentage(&b, p)
		pct = int(math.Round(pctFloat * 100.0))
		if p.FinishedAt != "" || pct >= 100 {
			pct = 100
			status = "Finished"
		} else if pct > 0 || p.PositionMS > 0 || p.ChapterFile != "" {
			status = "Reading"
		}
		if strings.HasPrefix(strings.TrimSpace(p.ExternalProgress), "{") {
			_ = json.Unmarshal([]byte(p.ExternalProgress), &location)
		}
	}

	bookmark := map[string]any{
		"LastModified":    lastMod,
		"ProgressPercent": pct,
	}
	if location != nil {
		bookmark["Location"] = location
	}

	return map[string]any{
		"Created":         lastMod,
		"CurrentBookmark": bookmark,
		"EntitlementId":   id,
		"LastModified":    lastMod,
		"PriorityTimestamp": lastMod,
		"Statistics": map[string]any{
			"LastModified": lastMod,
		},
		"StatusInfo": map[string]any{
			"LastModified": lastMod,
			"Status":       status,
			"TimesStartedReading": func() int {
				if status == "ReadyToRead" {
					return 0
				}
				return 1
			}(),
		},
	}
}

func (s *Server) handleKoboLibrarySync(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authKobo(w, r)
	if !ok {
		return
	}
	books, err := s.visibleBooksForUser(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	// Optional incremental sync filter via x-kobo-synctoken (base64 RFC3339 timestamp)
	var since time.Time
	if rawTok := strings.TrimSpace(r.Header.Get("x-kobo-synctoken")); rawTok != "" {
		if dec, err := base64.StdEncoding.DecodeString(rawTok); err == nil {
			var parsed struct {
				Timestamp string `json:"timestamp"`
			}
			if json.Unmarshal(dec, &parsed) == nil && parsed.Timestamp != "" {
				if t, err := time.Parse(time.RFC3339Nano, parsed.Timestamp); err == nil {
					since = t.UTC()
				}
			}
		}
	}

	koboSelection, err := s.DB.ListKoboBooks(u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	entitlements := make([]map[string]any, 0, len(koboSelection))
	for _, b := range books {
		if !b.HasEPUB || b.IsLegacy {
			continue
		}
		sel, ok := koboSelection[b.Slug]
		if !ok {
			continue
		}
		prog, _ := s.DB.GetProgress(u.ID, b.Slug)
		if !since.IsZero() {
			bookMod, _ := time.Parse(time.RFC3339Nano, b.UpdatedAt)
			selMod, _ := time.Parse(time.RFC3339Nano, sel.UpdatedAt)
			progMod := time.Time{}
			if prog != nil && prog.UpdatedAt != "" {
				progMod, _ = time.Parse(time.RFC3339Nano, prog.UpdatedAt)
			}
			if !bookMod.After(since) && !selMod.After(since) && !progMod.After(since) {
				continue
			}
		}
		id := koboBookID(b.Slug)
		created := b.AddedAt
		if created == "" {
			created = b.UpdatedAt
		}
		if created == "" {
			created = time.Now().UTC().Format(time.RFC3339)
		}
		lastMod := b.UpdatedAt
		if sel.UpdatedAt > lastMod {
			lastMod = sel.UpdatedAt
		}
		if sel.Removed {
			if since.IsZero() {
				continue
			}
			entitlements = append(entitlements, map[string]any{
				"ChangedEntitlement": map[string]any{
					"BookEntitlement": map[string]any{
						"Accessibility":       "Full",
						"ActivePeriod":        map[string]any{"From": created},
						"Created":             created,
						"CrossRevisionId":     id,
						"Id":                  id,
						"IsHiddenFromArchive": false,
						"IsLocked":            false,
						"IsRemoved":           true,
						"LastModified":        lastMod,
						"OriginCategory":      "Imported",
						"RevisionId":          id,
						"Status":              "Active",
					},
				},
			})
			continue
		}
		entitlements = append(entitlements, map[string]any{
			"NewEntitlement": map[string]any{
				"BookEntitlement": map[string]any{
					"Accessibility":        "Full",
					"ActivePeriod":         map[string]any{"From": created},
					"Created":              created,
					"CrossRevisionId":      id,
					"Id":                   id,
					"IsHiddenFromArchive":  false,
					"IsLocked":             false,
					"IsRemoved":            false,
					"LastModified":         lastMod,
					"OriginCategory":       "Imported",
					"RevisionId":           id,
					"Status":               "Active",
				},
				"BookMetadata": s.koboBookMetadata(r, token, b),
				"ReadingState": koboReadingState(b, prog),
			},
		})
	}

	nextTokJSON, _ := json.Marshal(map[string]string{
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
	})
	w.Header().Set("x-kobo-sync", "done")
	w.Header().Set("x-kobo-synctoken", base64.StdEncoding.EncodeToString(nextTokJSON))
	writeJSON(w, http.StatusOK, entitlements)
}

func (s *Server) handleKoboMetadata(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authKobo(w, r)
	if !ok {
		return
	}
	bookID := r.PathValue("bookID")
	book, err := s.findBookByKoboID(u, bookID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if book == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book not found"))
		return
	}
	writeJSON(w, http.StatusOK, []map[string]any{s.koboBookMetadata(r, token, *book)})
}

func (s *Server) handleKoboGetState(w http.ResponseWriter, r *http.Request) {
	u, _, ok := s.authKobo(w, r)
	if !ok {
		return
	}
	bookID := r.PathValue("bookID")
	book, err := s.findBookByKoboID(u, bookID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if book == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book not found"))
		return
	}
	prog, err := s.DB.GetProgress(u.ID, book.Slug)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, []map[string]any{koboReadingState(*book, prog)})
}

type koboStatePutPayload struct {
	ReadingStates []struct {
		EntitlementId   string `json:"EntitlementId"`
		LastModified    string `json:"LastModified"`
		CurrentBookmark struct {
			LastModified    string          `json:"LastModified"`
			ProgressPercent float64         `json:"ProgressPercent"`
			Location        json.RawMessage `json:"Location"`
		} `json:"CurrentBookmark"`
		StatusInfo struct {
			Status string `json:"Status"`
		} `json:"StatusInfo"`
	} `json:"ReadingStates"`
}

func (s *Server) handleKoboPutState(w http.ResponseWriter, r *http.Request) {
	u, _, ok := s.authKobo(w, r)
	if !ok {
		return
	}
	bookID := r.PathValue("bookID")
	book, err := s.findBookByKoboID(u, bookID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if book == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book not found"))
		return
	}

	var req koboStatePutPayload
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid json: %w", err))
		return
	}

	if len(req.ReadingStates) > 100 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("too many reading states in a single request (max 100)"))
		return
	}

	updateResults := make([]map[string]any, 0, len(req.ReadingStates))
	for _, st := range req.ReadingStates {
		pct := st.CurrentBookmark.ProgressPercent / 100.0
		if pct < 0 {
			pct = 0
		}
		if pct > 1 {
			pct = 1
		}
		if strings.EqualFold(st.StatusInfo.Status, "Finished") && pct == 0 {
			pct = 1.0
		}
		chapterFile, posMS := db.PercentageToChapterPos(book, pct)
		updatedAt := time.Now().UTC().Format(time.RFC3339Nano)
		for _, cand := range []string{st.CurrentBookmark.LastModified, st.LastModified} {
			if cand != "" {
				if t, err := time.Parse(time.RFC3339Nano, cand); err == nil {
					updatedAt = t.UTC().Format(time.RFC3339Nano)
					break
				}
			}
		}
		extLoc := ""
		if len(st.CurrentBookmark.Location) > 0 && string(st.CurrentBookmark.Location) != "null" && len(st.CurrentBookmark.Location) <= 4096 {
			extLoc = string(st.CurrentBookmark.Location)
		}

		finishedAt := ""
		if strings.EqualFold(st.StatusInfo.Status, "Finished") {
			finishedAt = updatedAt
		}
		updated, saved, err := s.DB.UpsertProgressIfNewer(db.ProgressRow{
			UserID:           u.ID,
			BookSlug:         book.Slug,
			ChapterFile:      chapterFile,
			PositionMS:       posMS,
			Percentage:       pct,
			ExternalProgress: extLoc,
			Device:           "Kobo",
			FinishedAt:       finishedAt,
			UpdatedAt:        updatedAt,
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if updated && saved != nil && s.Hub != nil {
			s.Hub.Publish("progress_updated", map[string]any{
				"user_id":  u.ID,
				"slug":     book.Slug,
				"progress": saved,
			})
		}
		entID := st.EntitlementId
		if entID == "" {
			entID = koboBookID(book.Slug)
		}
		updateResults = append(updateResults, map[string]any{
			"EntitlementId":         entID,
			"CurrentBookmarkResult": map[string]any{"Result": "Success"},
			"StatisticsResult":      map[string]any{"Result": "Success"},
			"StatusInfoResult":      map[string]any{"Result": "Success"},
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"RequestResult": "Success",
		"UpdateResults": updateResults,
	})
}

func (s *Server) handleKoboDownload(w http.ResponseWriter, r *http.Request) {
	u, _, ok := s.authKobo(w, r)
	if !ok {
		return
	}
	slug := strings.TrimSuffix(r.PathValue("slug"), ".epub")
	if !s.canAccessSlug(u, slug) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	s.serveOriginalEPUB(w, r.WithContext(auth.WithUser(r.Context(), u)), slug)
}

func (s *Server) handleKoboCover(w http.ResponseWriter, r *http.Request) {
	u, _, ok := s.authKobo(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if !s.canAccessSlug(u, slug) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	s.serveBookCoverFile(w, r, slug)
}

func (s *Server) handleKoboNoop(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authKobo(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
