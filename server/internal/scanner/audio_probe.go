package scanner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

var (
	discDirRe          = regexp.MustCompile(`(?i)^(?:cd|disc|disk|part|vol(?:ume)?|tape)\s*[-_.]?\s*\d+$`)
	naturalChunkRe     = regexp.MustCompile(`(\d+|\D+)`)
	unabridgedRe       = regexp.MustCompile(`(?i)\s*[\(\[]\s*(?:unabridged|abridged|audiobook)\s*[\)\]]\s*$`)
	readByRe           = regexp.MustCompile(`(?i)(?:read|narrated)\s+by\s+([^.;\n]+)`)
	leadingIndexRe     = regexp.MustCompile(`^\s*\d{1,3}\s*[.\-_)]\s+`)
	partSuffixRe       = regexp.MustCompile(`(?i)[\s._-]*(?:part|pt|disc|disk|cd|vol(?:ume)?)\s*[-_.]?\s*\d+(?:[\s._-]*(?:\d+kb|librivox))*\s*$`)
	mp3LowBitrateRe    = regexp.MustCompile(`(?i)_(?:64kb|32kb|vbr|128kb)$`)
	ignoreCoverStem    = regexp.MustCompile(`(?i)(?:spectrogram|waveform|thumb_wave)`)
	reAdblTagJunk      = regexp.MustCompile(`(?i)\|adbl\|`)
	reURLOrDomainTitle = regexp.MustCompile(`(?i)(?:https?://|www\.\S+|^(?:[a-z0-9-]+\.)+(?:com|net|org|io|info|biz|co|uk|ru|de|fr)(?:/\S*)?$)`)
	reWrapperJunk      = regexp.MustCompile(`(?i)\b(?:mp3wrap|mp3splt)\b`)
)

func TrackNeedsTranscode(ext, codec string) bool {
	ext = strings.ToLower(ext)
	codec = strings.ToLower(codec)
	if ext == ".wma" || strings.HasPrefix(codec, "wma") {
		return true
	}
	if codec != "" && codec != "aac" && codec != "mp3" && codec != "opus" && codec != "vorbis" && codec != "flac" && !strings.HasPrefix(codec, "pcm") {
		return true
	}
	return false
}

func IsDiscDirName(name string) bool {
	return discDirRe.MatchString(strings.TrimSpace(name))
}

type ProbedTrack struct {
	Path              string
	Ext               string
	DurationMS        int64
	Codec             string
	SampleRate        int
	Channels          int
	BitRate           int
	Tags              map[string]string
	Chapters          []db.EmbeddedChapterMeta
	HasAttachedPic   bool
	AttachedPicCodec string
	FastFingerprint  string
	SizeBytes        int64
	MtimeNS          int64
}

type AudioMetadata struct {
	Title       string
	Author      string
	Narrator    string
	Series      string
	SeriesIndex float64
	Year        int
	Genre       string
	Description string
}

type ffprobeOutput struct {
	Format struct {
		FormatName string            `json:"format_name"`
		Duration   string            `json:"duration"`
		BitRate    string            `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		CodecType   string            `json:"codec_type"`
		CodecName   string            `json:"codec_name"`
		SampleRate  string            `json:"sample_rate"`
		Channels    int               `json:"channels"`
		BitRate     string            `json:"bit_rate"`
		Duration    string            `json:"duration"`
		Tags        map[string]string `json:"tags"`
		Disposition map[string]int    `json:"disposition"`
	} `json:"streams"`
	Chapters []struct {
		StartTime string            `json:"start_time"`
		EndTime   string            `json:"end_time"`
		Tags      map[string]string `json:"tags"`
	} `json:"chapters"`
}

const (
	mediaProbeTimeout     = 30 * time.Second
	maxFFProbeOutputBytes = 16 << 20
)

func ProbeAudioFile(ctx context.Context, filePath string) (*ProbedTrack, error) {
	probeCtx, cancel := context.WithTimeout(ctx, mediaProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx,
		"ffprobe", "-v", "quiet",
		"-protocol_whitelist", "file",
		"-format_whitelist", fsutil.AllowedAudioDemuxers,
		"-print_format", "json",
		"-show_format", "-show_streams", "-show_chapters",
		"-i", filePath,
	)
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ffprobe %s pipe: %w", filepath.Base(filePath), err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("ffprobe %s: %w", filepath.Base(filePath), err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, maxFFProbeOutputBytes+1))
	if len(out) > maxFFProbeOutputBytes {
		cancel()
		_ = cmd.Wait()
		return nil, fmt.Errorf("ffprobe %s output exceeded %d bytes", filepath.Base(filePath), maxFFProbeOutputBytes)
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, fmt.Errorf("ffprobe %s read: %w", filepath.Base(filePath), readErr)
	}
	if waitErr != nil {
		return nil, fmt.Errorf("ffprobe %s: %w", filepath.Base(filePath), waitErr)
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("parse ffprobe JSON for %s: %w", filepath.Base(filePath), err)
	}
	if !fsutil.IsAllowedAudioFormatName(parsed.Format.FormatName) {
		return nil, fmt.Errorf("unsupported audio container %q in %s", parsed.Format.FormatName, filepath.Base(filePath))
	}

	audioIdx := -1
	picIdx := -1
	for i, s := range parsed.Streams {
		if s.CodecType == "audio" && audioIdx < 0 {
			audioIdx = i
		}
		if s.CodecType == "video" && picIdx < 0 {
			cn := strings.ToLower(s.CodecName)
			if s.Disposition["attached_pic"] == 1 || cn == "mjpeg" || cn == "png" || cn == "webp" {
				picIdx = i
			}
		}
	}
	if audioIdx < 0 {
		return nil, fmt.Errorf("no audio stream found in %s", filepath.Base(filePath))
	}
	as := parsed.Streams[audioIdx]

	tags := map[string]string{}
	for k, v := range as.Tags {
		if sv := strings.TrimSpace(v); sv != "" {
			tags[strings.ToLower(k)] = sv
		}
	}
	for k, v := range parsed.Format.Tags {
		if sv := strings.TrimSpace(v); sv != "" {
			tags[strings.ToLower(k)] = sv
		}
	}

	durRaw := parsed.Format.Duration
	if durRaw == "" {
		durRaw = as.Duration
	}
	var durationMS int64
	if f, err := strconv.ParseFloat(durRaw, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f < 1e9 {
		durationMS = int64(math.Round(f * 1000))
	}

	sr, _ := strconv.Atoi(as.SampleRate)
	br, _ := strconv.Atoi(parsed.Format.BitRate)
	if br == 0 {
		br, _ = strconv.Atoi(as.BitRate)
	}
	ch := as.Channels
	if ch <= 0 {
		ch = 1
	}

	var chapters []db.EmbeddedChapterMeta
	for i, rawCh := range parsed.Chapters {
		sf, err1 := strconv.ParseFloat(rawCh.StartTime, 64)
		ef, err2 := strconv.ParseFloat(rawCh.EndTime, 64)
		if err1 != nil || err2 != nil || math.IsNaN(sf) || math.IsInf(sf, 0) || math.IsNaN(ef) || math.IsInf(ef, 0) || sf < 0 || ef < 0 || sf >= 1e9 || ef >= 1e9 {
			continue
		}
		sMS := max(int64(0), int64(math.Round(sf*1000)))
		eMS := max(int64(0), int64(math.Round(ef*1000)))
		if durationMS > 0 && eMS > durationMS {
			eMS = durationMS
		}
		if eMS <= sMS {
			continue
		}
		title := ""
		for k, v := range rawCh.Tags {
			if strings.ToLower(k) == "title" {
				title = strings.TrimSpace(v)
				break
			}
		}
		if title == "" {
			title = fmt.Sprintf("Chapter %d", i+1)
		}
		chapters = append(chapters, db.EmbeddedChapterMeta{
			Title:   title,
			StartMS: sMS,
			EndMS:   eMS,
		})
	}

	tr := &ProbedTrack{
		Path:       filePath,
		Ext:        strings.ToLower(filepath.Ext(filePath)),
		DurationMS: durationMS,
		Codec:      strings.ToLower(as.CodecName),
		SampleRate: sr,
		Channels:   ch,
		BitRate:    br,
		Tags:       tags,
		Chapters:   chapters,
	}
	if picIdx >= 0 {
		tr.HasAttachedPic = true
		tr.AttachedPicCodec = strings.ToLower(parsed.Streams[picIdx].CodecName)
	}
	return tr, nil
}

// NaturalLess compares strings alphanumerically ("Chapter 2" < "Chapter 10").
func NaturalLess(a, b string) bool {
	ca := naturalChunkRe.FindAllString(strings.ToLower(a), -1)
	cb := naturalChunkRe.FindAllString(strings.ToLower(b), -1)
	n := len(ca)
	if len(cb) < n {
		n = len(cb)
	}
	for i := 0; i < n; i++ {
		if ca[i] == cb[i] {
			continue
		}
		na, errA := strconv.Atoi(ca[i])
		nb, errB := strconv.Atoi(cb[i])
		if errA == nil && errB == nil {
			if na != nb {
				return na < nb
			}
			// Equal numeric value: prefer shorter representation ("2" vs "02")
			if len(ca[i]) != len(cb[i]) {
				return len(ca[i]) < len(cb[i])
			}
			continue
		}
		return ca[i] < cb[i]
	}
	return len(ca) < len(cb)
}

func parsePosIntTag(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if i := strings.IndexByte(raw, '/'); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func trackNumberTag(tags map[string]string) (int, bool) {
	if v, ok := tags["track"]; ok {
		if n, ok := parsePosIntTag(v); ok {
			return n, true
		}
	}
	if v, ok := tags["tracknumber"]; ok {
		return parsePosIntTag(v)
	}
	return 0, false
}

func discNumberTag(tags map[string]string) int {
	if v, ok := tags["disc"]; ok {
		n, _ := parsePosIntTag(v)
		return n
	}
	if v, ok := tags["discnumber"]; ok {
		n, _ := parsePosIntTag(v)
		return n
	}
	return 0
}

// SortProbedTracks orders tracks by unique (disc, track) metadata when complete, else natural path order.
func SortProbedTracks(tracks []*ProbedTrack) {
	if len(tracks) <= 1 {
		return
	}
	type dtKey struct{ disc, track int }
	seen := map[dtKey]bool{}
	allHave := true
	for _, t := range tracks {
		tr, ok := trackNumberTag(t.Tags)
		if !ok {
			allHave = false
			break
		}
		k := dtKey{disc: discNumberTag(t.Tags), track: tr}
		if seen[k] {
			allHave = false
			break
		}
		seen[k] = true
	}
	if allHave {
		sort.Slice(tracks, func(i, j int) bool {
			di, dj := discNumberTag(tracks[i].Tags), discNumberTag(tracks[j].Tags)
			if di != dj {
				return di < dj
			}
			ti, _ := trackNumberTag(tracks[i].Tags)
			tj, _ := trackNumberTag(tracks[j].Tags)
			if ti != tj {
				return ti < tj
			}
			return NaturalLess(filepath.Base(tracks[i].Path), filepath.Base(tracks[j].Path))
		})
		return
	}
	sort.Slice(tracks, func(i, j int) bool {
		return NaturalLess(tracks[i].Path, tracks[j].Path)
	})
}

// DeduplicateFolderAudioFiles resolves redundant encodings of the SAME book inside a folder:
//  1. Internet Archive / LibriVox archive folders (single/part .m4b alongside redundant .mp3/.ogg
//     with IA sidecars or _64kb.mp3 / matching-stem siblings) -> keeps the .m4b(s).
//  2. Same-stem multi-format siblings (e.g. story1.mp3 + story1_64kb.mp3 + story1.ogg) -> keeps
//     the single highest-ranked format per stem, NEVER dropping unrelated books/chapters with
//     distinct stems in mixed folders!
func DeduplicateFolderAudioFiles(files []string) []string {
	if len(files) <= 1 {
		return files
	}
	byExt := map[string][]string{}
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f))
		byExt[ext] = append(byExt[ext], f)
	}

	// Detect Internet Archive / LibriVox single-book archive folder containing .m4b alongside redundant .mp3/.ogg tracks.
	if m4bs := byExt[".m4b"]; len(m4bs) > 0 && len(byExt) > 1 {
		dir := filepath.Dir(m4bs[0])
		dirLower := strings.ToLower(filepath.Base(dir))
		isLibriVoxArchive := strings.Contains(dirLower, "librivox")
		if !isLibriVoxArchive {
			for _, m := range m4bs {
				if strings.Contains(strings.ToLower(filepath.Base(m)), "librivox") {
					isLibriVoxArchive = true
					break
				}
			}
		}
		if !isLibriVoxArchive {
			if entries, err := os.ReadDir(dir); err == nil {
				for _, e := range entries {
					low := strings.ToLower(e.Name())
					if strings.HasSuffix(low, "_meta.xml") || strings.HasSuffix(low, "_meta.sqlite") || low == "__ia_thumb.jpg" {
						isLibriVoxArchive = true
						break
					}
				}
			}
		}
		// Also treat as redundant multi-format archive if non-.m4b files include matched _64kb.mp3 or .ogg duplicates
		if !isLibriVoxArchive && len(byExt[".mp3"]) > 0 && len(byExt[".ogg"]) > 0 {
			isLibriVoxArchive = true
		}
		if isLibriVoxArchive {
			sort.Slice(m4bs, func(i, j int) bool { return NaturalLess(m4bs[i], m4bs[j]) })
			return m4bs
		}
	}

	// Stem-based deduplication across formats and lower-bitrate MP3 siblings (never drops distinct stems!)
	type cand struct {
		path      string
		ext       string
		rank      int
		lowBittag bool
	}
	bestByStem := map[string]cand{}
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f))
		rawStem := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
		isLow := ext == ".mp3" && mp3LowBitrateRe.MatchString(rawStem)
		normStem := strings.ToLower(rawStem)
		if isLow {
			normStem = strings.ToLower(mp3LowBitrateRe.ReplaceAllString(rawStem, ""))
		}
		// Include relative parent subdir so CD1/01.mp3 and CD2/01.mp3 never collide on stem!
		stemKey := strings.ToLower(filepath.Dir(f)) + "\x00" + normStem
		r := fsutil.AudioExtRank(f)
		c := cand{path: f, ext: ext, rank: r, lowBittag: isLow}
		prev, exists := bestByStem[stemKey]
		if !exists {
			bestByStem[stemKey] = c
			continue
		}
		// Prefer higher-ranked extension; within same extension prefer non-_64kb over _64kb
		if c.rank < prev.rank || (c.rank == prev.rank && !c.lowBittag && prev.lowBittag) {
			bestByStem[stemKey] = c
		}
	}

	out := make([]string, 0, len(bestByStem))
	for _, c := range bestByStem {
		out = append(out, c.path)
	}
	sort.Slice(out, func(i, j int) bool {
		return NaturalLess(out[i], out[j])
	})
	return out
}

// GroupMultiM4BTracks splits or keeps together multiple .m4b files located in a single flat directory:
//   - Distinct `album` tags (e.g. "A to Z Mysteries/" with 22 books) -> 22 separate book groups
//   - Shared `album` tag (e.g. "story_mankind_0906/" Part 1..3) -> 1 multi-part book group
//   - Blank `album` fallback: group files sharing a common stem after stripping Part/Disc/CD suffixes
func GroupMultiM4BTracks(probed []*ProbedTrack) [][]*ProbedTrack {
	if len(probed) <= 1 {
		if len(probed) == 0 {
			return nil
		}
		return [][]*ProbedTrack{probed}
	}
	order := []string{}
	groups := map[string][]*ProbedTrack{}
	for _, tr := range probed {
		rawAlbum := strings.TrimSpace(tr.Tags["album"])
		if IsJunkAudioTitle(rawAlbum) {
			rawAlbum = strings.TrimSpace(tr.Tags["title"])
			if IsJunkAudioTitle(rawAlbum) {
				rawAlbum = ""
			}
		}
		album := textnorm.CleanWhitespace(strings.ToLower(rawAlbum))
		artist := textnorm.CleanWhitespace(strings.ToLower(tr.Tags["album_artist"]))
		if artist == "" {
			artist = textnorm.CleanWhitespace(strings.ToLower(tr.Tags["artist"]))
		}
		var key string
		if album != "" {
			key = "album:" + album + "|" + artist
		} else {
			stem := strings.TrimSuffix(filepath.Base(tr.Path), filepath.Ext(tr.Path))
			stripped := strings.TrimSpace(partSuffixRe.ReplaceAllString(stem, ""))
			if stripped != "" && stripped != stem {
				key = "part:" + strings.ToLower(stripped)
			} else {
				key = "file:" + tr.Path
			}
		}
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], tr)
	}
	out := make([][]*ProbedTrack, 0, len(order))
	for _, k := range order {
		g := groups[k]
		SortProbedTracks(g)
		out = append(out, g)
	}
	return out
}

func cleanAudioTitle(raw string) string {
	s := unabridgedRe.ReplaceAllString(strings.TrimSpace(raw), "")
	return textnorm.CleanWhitespace(s)
}

// IsJunkAudioTitle reports whether an audio tag value (typically `album` or `title`)
// is obviously non-title junk — such as an Audible Reels promo URL (`https://... |adbl| ...`),
// an Mp3Wrap/Mp3Splt placeholder, a bare website domain (`AudioBooksForFree.Com`), or
// generic disc/track/unknown placeholders (`Unknown album (...)`, `Disc_01`).
func IsJunkAudioTitle(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if reAdblTagJunk.MatchString(s) || reURLOrDomainTitle.MatchString(s) || reWrapperJunk.MatchString(s) {
		return true
	}
	return reJunkTitle.MatchString(s)
}

// looksLikeBlurbAlbum detects when a single-file audiobook's `album` tag carries a
// marketing blurb instead of the title while `title` holds the actual clean book title.
func looksLikeBlurbAlbum(rawAlbum, rawTitle string) bool {
	a := cleanAudioTitle(rawAlbum)
	t := cleanAudioTitle(rawTitle)
	if a == "" || t == "" || IsJunkAudioTitle(t) {
		return false
	}
	if len(a) <= 120 {
		return false
	}
	if strings.Contains(strings.ToLower(a), strings.ToLower(t)) {
		return false
	}
	return strings.Contains(a, ". ") || strings.Contains(a, "! ") || strings.Contains(a, "? ") ||
		strings.HasSuffix(a, ".") || strings.HasSuffix(a, "!") || strings.HasSuffix(a, "?")
}

// InferAudiobookMetadata mirrors varrovox/audiobook.py:_infer_metadata with directory fallback.
func InferAudiobookMetadata(tracks []*ProbedTrack, unitName, parentDirName string) AudioMetadata {
	if len(tracks) == 0 {
		return AudioMetadata{Title: cleanAudioTitle(unitName)}
	}
	first := tracks[0]
	tags := first.Tags

	rawAlbum := strings.TrimSpace(tags["album"])
	rawTrackTitle := strings.TrimSpace(tags["title"])

	var rawTitle string
	if rawAlbum != "" && !IsJunkAudioTitle(rawAlbum) && !strings.HasSuffix(rawAlbum, ":") {
		if len(tracks) == 1 && looksLikeBlurbAlbum(rawAlbum, rawTrackTitle) {
			rawTitle = rawTrackTitle
		} else {
			rawTitle = rawAlbum
		}
	}
	if rawTitle == "" && len(tracks) == 1 && rawTrackTitle != "" && !IsJunkAudioTitle(rawTrackTitle) && !strings.HasSuffix(rawTrackTitle, ":") {
		rawTitle = rawTrackTitle
	}
	if rawTitle == "" {
		rawTitle = leadingIndexRe.ReplaceAllString(unitName, "")
	}
	title := cleanAudioTitle(rawTitle)
	if title == "" {
		title = "Untitled Audiobook"
	}

	series, seriesIndex := extractAudioSeriesFromTags(tags)
	if series == "" {
		for _, cand := range []string{title, unitName} {
			if cleanT, ps, pn, ok := ParseSeriesFromTitle(cand); ok {
				series = ps
				seriesIndex = pn
				if cand == title && cleanT != "" {
					title = cleanT
				}
				break
			}
		}
	}

	albumArtist := tags["album_artist"]
	if albumArtist == "" {
		albumArtist = tags["albumartist"]
	}
	artist := tags["artist"]
	composer := tags["composer"]
	if composer == "" {
		composer = tags["narrator"]
	}
	if composer == "" {
		composer = tags["performer"]
	}

	author := CleanAuthorString(albumArtist)
	if author == "" {
		author = CleanAuthorString(artist)
	}
	if author == "" && parentDirName != "" && !reCatalogDirKeywords.MatchString(parentDirName) {
		candParent := CleanAuthorString(parentDirName)
		candSeriesNorm := textnorm.NormalizeSeriesKey(CleanSeriesFolderName(parentDirName))
		if candParent != "" && (series == "" || (textnorm.NormalizeSeriesKey(candParent) != textnorm.NormalizeSeriesKey(series) && candSeriesNorm != textnorm.NormalizeSeriesKey(series))) {
			author = candParent
		}
	}

	narrator := composer
	if narrator == "" && artist != "" && albumArtist != "" && !strings.EqualFold(artist, albumArtist) {
		narrator = artist
	}
	if narrator == "" {
		for _, fk := range []string{"comment", "description", "synopsis"} {
			if m := readByRe.FindStringSubmatch(tags[fk]); len(m) == 2 {
				narrator = strings.TrimSpace(m[1])
				break
			}
		}
	}

	year := 0
	for _, yk := range []string{"date", "year", "creation_time"} {
		if y := textnorm.ExtractYear4(tags[yk]); y >= 1000 && y <= 2100 {
			year = y
			break
		}
	}

	genre := textnorm.FormatGenres(textnorm.ParseGenres(tags["genre"]))
	desc := tags["description"]
	if desc == "" {
		desc = tags["synopsis"]
	}
	if IsJunkSeriesName(series) || (series != "" && seriesIndex <= 0 && author != "" && textnorm.NormalizeAuthorKey(series) == textnorm.NormalizeAuthorKey(author)) {
		series = ""
		seriesIndex = 0
	}

	return AudioMetadata{
		Title:       title,
		Author:      strings.TrimSpace(author),
		Narrator:    strings.TrimSpace(narrator),
		Series:      strings.TrimSpace(series),
		SeriesIndex: seriesIndex,
		Year:        year,
		Genre:       strings.TrimSpace(genre),
		Description: strings.TrimSpace(desc),
	}
}

// FindAudiobookSidecarCover locates a confined regular cover image inside bookDir, ignoring waveform/spectrogram PNGs.
func FindAudiobookSidecarCover(rootPath, bookDir string) string {
	entries, err := os.ReadDir(bookDir)
	if err != nil {
		return ""
	}
	var images []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if !fsutil.IsCoverExt(e.Name()) {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		if ignoreCoverStem.MatchString(stem) {
			continue
		}
		full := filepath.Join(bookDir, e.Name())
		if rootPath != "" {
			if ok, _ := fsutil.IsPathInsideDir(rootPath, full); !ok {
				continue
			}
		}
		images = append(images, full)
	}
	if len(images) == 0 {
		return ""
	}
	sort.Slice(images, func(i, j int) bool { return NaturalLess(images[i], images[j]) })
	preferred := []string{"cover", "folder", "front", "artwork", "album", "__ia_thumb"}
	for _, pref := range preferred {
		for _, img := range images {
			stem := strings.ToLower(strings.TrimSuffix(filepath.Base(img), filepath.Ext(img)))
			if stem == pref || strings.HasPrefix(stem, pref) {
				return img
			}
		}
	}
	if len(images) == 1 {
		return images[0]
	}
	return ""
}

func ExtractEmbeddedCover(ctx context.Context, trackPath, outPath, picCodec string) error {
	extractCtx, cancel := context.WithTimeout(ctx, mediaProbeTimeout)
	defer cancel()
	vcodec := "mjpeg"
	if picCodec == "mjpeg" || picCodec == "png" {
		vcodec = "copy"
	}
	cmd := exec.CommandContext(extractCtx,
		"ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-protocol_whitelist", "file",
		"-format_whitelist", fsutil.AllowedAudioDemuxers,
		"-i", trackPath,
		"-an", "-map", "0:v:0", "-frames:v", "1", "-c:v", vcodec,
		"-fs", "16M",
		outPath,
	)
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

func CacheAudiobookCover(
	ctx context.Context,
	cacheDir, rootPath, fingerprint, sidecarPath, embeddedTrackPath, embeddedCodec string,
	extractFn func(ctx context.Context, trackPath, outPath, codec string) error,
) string {
	return cacheCoverImage(cacheDir, rootPath, fingerprint, sidecarPath, func() []byte {
		if embeddedTrackPath == "" || extractFn == nil {
			return nil
		}
		ext := ".jpg"
		if embeddedCodec == "png" {
			ext = ".png"
		}
		tmpFile, err := os.CreateTemp("", "varrovox-emb-cover-*"+ext)
		if err != nil {
			return nil
		}
		tmpPath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(tmpPath)
		if err := extractFn(ctx, embeddedTrackPath, tmpPath, embeddedCodec); err != nil {
			return nil
		}
		b, err := fsutil.ReadFileBounded(tmpPath, 16<<20)
		if err != nil {
			return nil
		}
		return b
	})
}

// BuildChapterMetaFromTracks produces db.BookChapterMeta matching external alignment v2 chapter entries.
func BuildChapterMetaFromTracks(tracks []db.BookAudioTrackRow) ([]db.BookChapterMeta, int64) {
	useEmbedded := false
	if len(tracks) == 1 && len(tracks[0].Chapters) >= 1 {
		useEmbedded = true
	} else {
		for _, t := range tracks {
			if len(t.Chapters) >= 2 {
				useEmbedded = true
				break
			}
		}
	}

	var out []db.BookChapterMeta
	var totalDur int64
	idx := 0
	for _, t := range tracks {
		if useEmbedded && len(t.Chapters) > 0 {
			for _, ech := range t.Chapters {
				idx++
				dur := ech.EndMS - ech.StartMS
				if dur < 0 {
					dur = 0
				}
				title := strings.TrimSpace(ech.Title)
				if title == "" {
					title = fmt.Sprintf("Chapter %d", idx)
				}
				out = append(out, db.BookChapterMeta{
					File:       library.ExternalChapterFile(idx, title),
					Title:      title,
					DurationMS: dur,
				})
				totalDur += dur
			}
		} else {
			idx++
			stem := strings.TrimSuffix(filepath.Base(t.SourcePath), filepath.Ext(t.SourcePath))
			title := cleanAudioTitle(leadingIndexRe.ReplaceAllString(stem, ""))
			if title == "" {
				title = fmt.Sprintf("Track %d", idx)
			}
			out = append(out, db.BookChapterMeta{
				File:       t.TrackID + t.Ext,
				Title:      title,
				DurationMS: t.DurationMS,
			})
			totalDur += t.DurationMS
		}
	}
	return out, totalDur
}
