package discover

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func fakeJPEGBytes() []byte {
	// Valid JPEG SOI + JFIF header padded past 512 bytes
	buf := make([]byte, 1024)
	copy(buf, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01})
	buf[len(buf)-2] = 0xFF
	buf[len(buf)-1] = 0xD9
	return buf
}

func TestSearchMetadataAndAudnexusEnrichment(t *testing.T) {
	svc := New(config.Config{CacheDir: t.TempDir()}, nil)
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.audible.com"):
				return jsonResp(200, `{
					"products": [{
						"asin": "B0764LBS4B",
						"title": "Horus Rising",
						"subtitle": "The Horus Heresy, Book 1",
						"authors": [{"name": "Dan Abnett"}],
						"narrators": [{"name": "Toby Longworth"}],
						"series": [{"title": "The Horus Heresy", "sequence": "1"}],
						"release_date": "2017-01-01",
						"product_images": {"1000": "https://m.media-amazon.com/images/I/91JlbNDrXYL._SL1000_.jpg"},
						"merchandising_summary": "Short blurb.",
						"category_ladders": [{"ladder": [{"name": "Sci-Fi"}, {"name": "Science Fiction"}]}],
						"runtime_length_min": 734
					}]
				}`), nil
			case strings.Contains(r.URL.Host, "api.audnex.us"):
				return jsonResp(200, `{
					"asin": "B0764LBS4B",
					"title": "Horus Rising",
					"copyright": 2006,
					"isbn": "9781782514602",
					"image": "https://m.media-amazon.com/images/I/91JlbNDrXYL.jpg",
					"summary": "<p>It is the 31st millennium.</p><p>Warmaster Horus rises.</p>",
					"seriesPrimary": {"name": "The Horus Heresy", "position": "1"}
				}`), nil
			case strings.Contains(r.URL.Host, "itunes.apple.com"):
				return jsonResp(200, `{
					"results": [{
						"trackId": 999111,
						"trackName": "Horus Rising",
						"artistName": "Dan Abnett",
						"releaseDate": "2006-04-01T00:00:00Z",
						"genres": ["Books", "Sci-Fi & Fantasy"],
						"artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/cover.jpg/100x100bb.jpg",
						"description": "<b>Book 1</b><br/>The story begins."
					}]
				}`), nil
			case strings.Contains(r.URL.Host, "openlibrary.org"):
				return jsonResp(200, `{"docs":[]}`), nil
			default:
				return jsonResp(404, `{}`), nil
			}
		}),
	}

	cands, err := svc.SearchMetadata(context.Background(), MetadataSearchRequest{
		Title:       "Horus Rising",
		Author:      "Dan Abnett",
		Series:      "The Horus Heresy",
		IsAudiobook: true,
		Provider:    "all",
	})
	if err != nil {
		t.Fatalf("SearchMetadata failed: %v", err)
	}
	if len(cands) < 2 {
		t.Fatalf("expected >= 2 candidates, got %d", len(cands))
	}
	// Audible should rank first for audiobooks
	top := cands[0]
	if top.Source != "audible" || top.Narrator != "Toby Longworth" || top.Series != "The Horus Heresy" || top.SeriesIndex != 1 {
		t.Fatalf("unexpected top Audible hit: %+v", top)
	}
	if !strings.HasPrefix(top.PreviewURL, "/api/metadata/preview-cover?url=") {
		t.Fatalf("expected proxied preview URL, got %q", top.PreviewURL)
	}

	// Enrich via Audnexus should fill original copyright year 2006, ISBN, and stripped HTML summary
	enriched := svc.EnrichMetadataCandidate(context.Background(), top)
	if enriched.Year != 2006 || enriched.ISBN != "9781782514602" {
		t.Fatalf("expected copyright 2006 and ISBN from Audnexus, got year=%d isbn=%q", enriched.Year, enriched.ISBN)
	}
	if strings.Contains(enriched.Description, "<p>") || !strings.Contains(enriched.Description, "Warmaster Horus rises.") {
		t.Fatalf("expected clean stripped summary, got %q", enriched.Description)
	}

	// Verify Apple Books upgraded cover to 1000x1000bb.jpg
	var appleHit *MetadataCandidate
	for i := range cands {
		if cands[i].Source == "apple" {
			appleHit = &cands[i]
			break
		}
	}
	if appleHit == nil || !strings.HasSuffix(appleHit.CoverURL, "/1000x1000bb.jpg") {
		t.Fatalf("expected upgraded Apple cover URL, got %+v", appleHit)
	}
}

func TestBestMetadataMatchNarratorInAuthorAndNonBookSkip(t *testing.T) {
	svc := New(config.Config{CacheDir: t.TempDir()}, nil)
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "api.audible.com") {
				return jsonResp(200, `{
					"products": [{
						"asin": "B002V8L67S",
						"title": "A Hero's Guide to Deadly Dragons",
						"authors": [{"name": "Cressida Cowell"}],
						"narrators": [{"name": "David Tennant"}],
						"series": [{"title": "How to Train Your Dragon", "sequence": "6"}],
						"release_date": "2008-05-01",
						"product_images": {"1000": "https://m.media-amazon.com/images/I/dragon._SL1000_.jpg"}
					}]
				}`), nil
			}
			if strings.Contains(r.URL.Host, "api.audnex.us") {
				return jsonResp(200, `{"asin":"B002V8L67S","title":"A Hero's Guide to Deadly Dragons","copyright":2008}`), nil
			}
			return jsonResp(200, `{"results":[],"docs":[]}`), nil
		}),
	}

	// Narrator erroneously tagged as Author -> should match with AuthorWasNarrator = true
	hit, err := svc.BestMetadataMatch(context.Background(), db.BookRow{
		Slug:        "a-heros-guide-to-deadly-dragons",
		Title:       "A Hero's Guide to Deadly Dragons",
		Author:      "David Tennant",
		AudioSource: "imported",
		HasEPUB:     false,
	}, "auto")
	if err != nil {
		t.Fatalf("BestMetadataMatch error: %v", err)
	}
	if hit == nil {
		t.Fatalf("expected high-confidence match for Cressida Cowell / David Tennant")
	}
	if !hit.AuthorWasNarrator || hit.Author != "Cressida Cowell" || hit.Narrator != "David Tennant" {
		t.Fatalf("expected AuthorWasNarrator fix, got %+v", hit)
	}

	// Non-book radio broadcasts / raw URLs must be skipped without hitting providers
	for _, bad := range []db.BookRow{
		{Title: "Late Night Broadcast 9/23/2023", Author: "Radio Archive"},
		{Title: "Weekly History Podcast Episode 42", Author: "Podcast Feed"},
		{Title: "http://mp3splt.sourceforge.net", Author: "File wrapped with Mp3Wrap"},
	} {
		skipHit, err := svc.BestMetadataMatch(context.Background(), bad, "auto")
		if err != nil || skipHit != nil {
			t.Fatalf("expected non-book %q to be skipped, got hit=%+v err=%v", bad.Title, skipHit, err)
		}
	}
}

func TestDownloadCoverImageValidation(t *testing.T) {
	svc := New(config.Config{CacheDir: t.TempDir()}, nil)
	jpegData := fakeJPEGBytes()
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "html") {
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body:       io.NopCloser(strings.NewReader("<html>" + strings.Repeat("x", 600) + "</html>")),
				}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
				Body:       io.NopCloser(bytes.NewReader(jpegData)),
			}, nil
		}),
	}

	// Disallowed host rejected when allowAnyPublicHost=false
	if _, _, _, err := svc.DownloadCoverImage(context.Background(), "https://evil.example/cover.jpg", false); err == nil {
		t.Fatalf("expected disallowed host error")
	}
	// Allowed host with valid JPEG succeeds
	data, ct, ext, err := svc.DownloadCoverImage(context.Background(), "https://m.media-amazon.com/images/I/cover.jpg", false)
	if err != nil || ct != "image/jpeg" || ext != ".jpg" || len(data) != len(jpegData) {
		t.Fatalf("expected valid jpeg cover, got len=%d ct=%q ext=%q err=%v", len(data), ct, ext, err)
	}
	// HTML disguised as image rejected even when allowAnyPublicHost=true
	if _, _, _, err := svc.DownloadCoverImage(context.Background(), "https://example.org/fake-html.jpg", true); err == nil {
		t.Fatalf("expected HTML masquerading as image to be rejected")
	}
}

func TestRealWorldMatchingGaps(t *testing.T) {
	svc := New(config.Config{CacheDir: t.TempDir()}, nil)
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			q := strings.ToLower(r.URL.Query().Get("keywords") + r.URL.Query().Get("term"))
			switch {
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "deadly dragons"):
				// Audible prepends series with colon!
				return jsonResp(200, `{"products":[{
					"asin":"B002V8L67S",
					"title":"A How to Train Your Dragon: A Hero's Guide to Deadly Dragons",
					"authors":[{"name":"Cressida Cowell"}],
					"narrators":[{"name":"David Tennant"}],
					"series":[{"title":"How to Train Your Dragon","sequence":"6"}],
					"product_images":{"1000":"https://m.media-amazon.com/images/I/dragon._SL1000_.jpg"}
				}]}`), nil
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "pirate"):
				return jsonResp(200, `{"products":[{
					"asin":"B0074EAZG4",
					"title":"How to Train Your Dragon: How to Be a Pirate",
					"authors":[{"name":"Cressida Cowell"}],
					"narrators":[{"name":"David Tennant"}],
					"series":[{"title":"How to Train Your Dragon","sequence":"2"}],
					"product_images":{"1000":"https://m.media-amazon.com/images/I/pirate._SL1000_.jpg"}
				}]}`), nil
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "brief history") && strings.Contains(q, "great courses"):
				return jsonResp(200, `{"products":[{
					"asin":"B00DTO457G",
					"title":"A Brief History of the World",
					"authors":[{"name":"Peter N. Stearns"},{"name":"The Great Courses"}],
					"narrators":[{"name":"Peter N. Stearns"}],
					"product_images":{"1000":"https://m.media-amazon.com/images/I/world._SL1000_.jpg"}
				}]}`), nil
			case strings.Contains(r.URL.Host, "itunes.apple.com") && strings.Contains(q, "stage fright"):
				// Apple Books includes illustrator alongside author!
				return jsonResp(200, `{"results":[{
					"trackId":111222,
					"trackName":"Stage Fright on a Summer Night",
					"artistName":"Mary Pope Osborne & Sal Murdocca",
					"releaseDate":"2002-03-12T00:00:00Z",
					"artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/mth25.jpg/100x100bb.jpg",
					"description":"Jack and Annie visit Shakespeare."
				}]}`), nil
			case strings.Contains(r.URL.Host, "itunes.apple.com") && strings.Contains(q, "volcano"):
				// Subtle preposition typo ("on" vs "Under") with matching author!
				return jsonResp(200, `{"results":[{
					"trackId":111333,
					"trackName":"Vacation Under the Volcano",
					"artistName":"Mary Pope Osborne & Sal Murdocca",
					"releaseDate":"1998-06-30T00:00:00Z",
					"artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/mth13.jpg/100x100bb.jpg",
					"description":"Jack and Annie visit Pompeii."
				}]}`), nil
			default:
				return jsonResp(200, `{"products":[],"results":[],"docs":[]}`), nil
			}
		}),
	}

	// 1. Colon-prefixed series title on Audible + narrator-in-author
	h1, _ := svc.BestMetadataMatch(context.Background(), db.BookRow{
		Title: "A Hero's Guide to Deadly Dragons", Author: "David Tennant", AudioSource: "imported",
	}, "auto")
	if h1 == nil || !h1.AuthorWasNarrator || h1.Author != "Cressida Cowell" {
		t.Fatalf("expected colon-prefixed Deadly Dragons match, got %+v", h1)
	}

	// 2. Trailing bare digit ("How to be a Pirate 1") + colon-prefixed Audible title
	h2, _ := svc.BestMetadataMatch(context.Background(), db.BookRow{
		Title: "How to be a Pirate 1", Author: "David Tennant", AudioSource: "imported",
	}, "auto")
	if h2 == nil || h2.Author != "Cressida Cowell" || h2.SeriesIndex != 2 {
		t.Fatalf("expected How to be a Pirate match, got %+v", h2)
	}

	// 3. Space-separated series+number title + multi-author Apple Books match ("Mary Pope Osborne & Sal Murdocca")
	h3, _ := svc.BestMetadataMatch(context.Background(), db.BookRow{
		Title: "Magic Tree House 25 Stage Fright on a Summer Night", Author: "Artist", Series: "Magic Tree House", AudioSource: "imported",
	}, "auto")
	if h3 == nil || h3.Source != "apple" || !strings.HasSuffix(h3.CoverURL, "/1000x1000bb.jpg") {
		t.Fatalf("expected Apple Books match for Magic Tree House 25, got %+v", h3)
	}

	// 4. Preposition typo ("Vacation on the Volcano" vs "Vacation Under the Volcano") with matching author
	h4, _ := svc.BestMetadataMatch(context.Background(), db.BookRow{
		Title: "Vacation on the Volcano", Author: "Mary Pope Osborne", Series: "Magic Tree House", AudioSource: "imported",
	}, "auto")
	if h4 == nil || h4.Title != "Vacation Under the Volcano" {
		t.Fatalf("expected Vacation Under the Volcano match, got %+v", h4)
	}

	// 5. The Teaching Company -> Audible "The Great Courses"
	h5, _ := svc.BestMetadataMatch(context.Background(), db.BookRow{
		Title: "A Brief History of the World", Author: "The Teaching Company", AudioSource: "imported",
	}, "auto")
	if h5 == nil || h5.Source != "audible" || h5.CoverURL == "" {
		t.Fatalf("expected Teaching Company / Great Courses Audible match, got %+v", h5)
	}

	if !IsJunkAuthor("Artist") || !IsJunkAuthor("Unknown artist") || !IsJunkAuthor("Track") || IsJunkAuthor("Mary Pope Osborne") {
		t.Fatalf("IsJunkAuthor classification mismatch")
	}
}

func TestOriginalPublishYearPreferredOverReissue(t *testing.T) {
	svc := New(config.Config{CacheDir: t.TempDir()}, nil)
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "itunes.apple.com"):
				return jsonResp(200, `{"results":[{
					"trackId": 555001,
					"trackName": "Redwall",
					"artistName": "Brian Jacques",
					"releaseDate": "2025-01-15T00:00:00Z",
					"artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/redwall.jpg/100x100bb.jpg",
					"description": "Welcome to Redwall Abbey."
				}]}`), nil
			case strings.Contains(r.URL.Host, "openlibrary.org"):
				return jsonResp(200, `{"docs":[{
					"key": "/works/OL12345W",
					"title": "Redwall",
					"author_name": ["Brian Jacques"],
					"first_publish_year": 1986
				}]}`), nil
			default:
				return jsonResp(200, `{"products":[],"results":[],"docs":[]}`), nil
			}
		}),
	}

	// BestMetadataMatch for ebook hits Apple first (reissue 2025), then refines with Open Library (1986)
	hit, err := svc.BestMetadataMatch(context.Background(), db.BookRow{
		Slug:    "redwall",
		Title:   "Redwall",
		Author:  "Brian Jacques",
		HasEPUB: true,
	}, "auto")
	if err != nil || hit == nil {
		t.Fatalf("expected Redwall match, got hit=%+v err=%v", hit, err)
	}
	if hit.Year != 1986 {
		t.Fatalf("expected original publish year 1986 instead of Apple reissue 2025, got %d", hit.Year)
	}

	// SearchMetadata("all") also cross-pollinates Open Library's 1986 onto the Apple Books hit
	cands, err := svc.SearchMetadata(context.Background(), MetadataSearchRequest{
		Title:    "Redwall",
		Author:   "Brian Jacques",
		Provider: "all",
	})
	if err != nil || len(cands) == 0 {
		t.Fatalf("SearchMetadata failed: %v", err)
	}
	for _, c := range cands {
		if c.Source == "apple" && c.Year != 1986 {
			t.Fatalf("expected Apple candidate year refined to 1986 from Open Library, got %d", c.Year)
		}
	}
}

func TestLookupSeriesOrderCanonicalAndMismatch(t *testing.T) {
	svc := New(config.Config{CacheDir: t.TempDir()}, nil)
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			q := strings.ToLower(r.URL.Query().Get("keywords") + " " + r.URL.Query().Get("q"))
			switch {
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "redwall"):
				return jsonResp(200, `{"products":[{
					"asin":"B0BM1MPRXD","title":"Redwall","authors":[{"name":"Brian Jacques"}],
					"series":[{"title":"Redwall","sequence":"1"}],"release_date":"2022-12-06"
				}]}`), nil
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "brocktree"):
				return jsonResp(200, `{"products":[{
					"asin":"B0BDSJWFNF","title":"Lord Brocktree","authors":[{"name":"Brian Jacques"}],
					"series":[{"title":"Redwall","sequence":"13"}],"release_date":"2022-12-01"
				}]}`), nil
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "long patroll"):
				// Simulate Audible missing the typo until retried with Open Library's corrected title
				return jsonResp(200, `{"products":[]}`), nil
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "long patrol"):
				return jsonResp(200, `{"products":[{
					"asin":"B002VA9E1S","title":"The Long Patrol","authors":[{"name":"Brian Jacques"}],
					"series":[{"title":"Redwall","sequence":"10"}],"release_date":"2007-07-18"
				}]}`), nil
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "ender"):
				return jsonResp(200, `{"products":[{
					"asin":"B002V5D123","title":"Ender's Shadow","authors":[{"name":"Orson Scott Card"}],
					"series":[{"title":"The Shadow Series","sequence":"1"}],"release_date":"2008-01-01"
				}]}`), nil
			case strings.Contains(r.URL.Host, "openlibrary.org") && strings.Contains(q, "redwall"):
				return jsonResp(200, `{"docs":[{"key":"/works/OL1W","title":"Redwall","author_name":["Brian Jacques"],"first_publish_year":1986}]}`), nil
			case strings.Contains(r.URL.Host, "openlibrary.org") && strings.Contains(q, "brocktree"):
				return jsonResp(200, `{"docs":[{"key":"/works/OL2W","title":"Lord Brocktree","author_name":["Brian Jacques"],"first_publish_year":2000}]}`), nil
			case strings.Contains(r.URL.Host, "openlibrary.org") && strings.Contains(q, "patrol"):
				return jsonResp(200, `{"docs":[{"key":"/works/OL3W","title":"The Long Patrol","author_name":["Brian Jacques"],"first_publish_year":1997}]}`), nil
			default:
				return jsonResp(200, `{"products":[],"docs":[]}`), nil
			}
		}),
	}

	prev, err := svc.LookupSeriesOrder(context.Background(), "Redwall", []SeriesOrderBookInput{
		{BookSlug: "lord-brocktree", Title: "Lord Brocktree", Author: "Brian Jacques", CurrentSequence: 1, CurrentYear: 2000},
		{BookSlug: "redwall", Title: "Redwall", Author: "Brian Jacques", CurrentSequence: 9, CurrentYear: 2025},
		{BookSlug: "the-long-patroll", Title: "The Long Patroll", Author: "Brian Jacques", CurrentSequence: 12, CurrentYear: 0},
	})
	if err != nil {
		t.Fatalf("LookupSeriesOrder failed: %v", err)
	}
	if len(prev.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(prev.Items))
	}
	// Sorted by suggested sequence: Redwall (#1, 1986), The Long Patroll (#10, 1997), Lord Brocktree (#13, 2000)
	if prev.Items[0].BookSlug != "redwall" || prev.Items[0].SuggestedSequence != 1 || prev.Items[0].SuggestedYear != 1986 || prev.Items[0].Status != "matched" {
		t.Fatalf("unexpected item[0]: %+v", prev.Items[0])
	}
	if prev.Items[1].BookSlug != "the-long-patroll" || prev.Items[1].SuggestedSequence != 10 || prev.Items[1].SuggestedYear != 1997 {
		t.Fatalf("expected typo recovery for The Long Patroll, got %+v", prev.Items[1])
	}
	if prev.Items[2].BookSlug != "lord-brocktree" || prev.Items[2].SuggestedSequence != 13 || prev.Items[2].SuggestedYear != 2000 {
		t.Fatalf("unexpected item[2]: %+v", prev.Items[2])
	}
	if prev.ChangedSeqCount != 3 || prev.ChangedYearCount != 2 {
		t.Fatalf("unexpected counts: %+v", prev)
	}

	// Sub-series mismatch should be flagged, not silently overwritten
	enderPrev, err := svc.LookupSeriesOrder(context.Background(), "Ender's Game", []SeriesOrderBookInput{
		{BookSlug: "enders-shadow", Title: "Ender's Shadow", Author: "Orson Scott Card", CurrentSequence: 1, CurrentYear: 1999},
	})
	if err != nil || len(enderPrev.Items) != 1 {
		t.Fatalf("Ender LookupSeriesOrder failed: %v", err)
	}
	if enderPrev.Items[0].Status != "series_mismatch" || enderPrev.Items[0].SuggestedSequence != 0 || enderPrev.MismatchCount != 1 {
		t.Fatalf("expected series_mismatch flag for Ender's Shadow, got %+v", enderPrev.Items[0])
	}
}
