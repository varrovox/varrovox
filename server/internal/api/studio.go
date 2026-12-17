package api

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
)

func (s *Server) handleGetScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	dir, err := s.Lib.BookDir(r.PathValue("slug"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "scan.json"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"exists": false})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	writeMaybeGzip(w, r, http.StatusOK, raw)
}

func (s *Server) handleRunScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !s.ensureExtractableEPUB(w, slug) {
		return
	}
	job, err := s.Jobs.Enqueue(slug, model.JobKindScan, map[string]any{})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleGetBookLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	doc, err := s.Lib.ReadBookLexicon(r.PathValue("slug"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handlePutBookLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var doc library.LexiconDoc
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Lib.WriteBookLexicon(slug, doc); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListLexicons(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	list, err := s.Lib.ListSharedLexicons()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lexicons": list})
}

func (s *Server) handleRecommendedLexicons(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	recs, err := s.Lib.RecommendSharedLexicons(slug)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"recommendations": []library.SharedLexiconRecommendation{}})
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recommendations": recs})
}

func (s *Server) handleGetSharedLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	doc, err := s.Lib.ReadSharedLexicon(r.PathValue("name"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handlePutSharedLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	name := r.PathValue("name")
	var doc library.LexiconDoc
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Lib.WriteSharedLexicon(name, doc); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetScript(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	view, err := s.Lib.ReadChapterScript(r.PathValue("slug"), r.PathValue("file"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handlePatchScript(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var patch library.SentencePatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	view, err := s.Lib.PatchChapterScript(r.PathValue("slug"), r.PathValue("file"), patch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleSay(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if row, _ := s.DB.GetBook(slug); row != nil {
		if !row.HasEPUB && !row.IsLegacy {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("audio-only books have no EPUB script for this action"))
			return
		}
		if row.HasEPUB && !row.EpubExtracted {
			if err := s.Lib.EnsureBookToml(slug); err != nil {
				writeErr(w, http.StatusConflict, fmt.Errorf("prepare/extract this external EPUB first via POST /api/books/%s/prepare", slug))
				return
			}
		}
	}
	var req struct {
		Text     string              `json:"text"`
		Raw      bool                `json:"raw"`
		Voice    string              `json:"voice"`
		Lang     string              `json:"lang"`
		Speed    float64             `json:"speed"`
		Override *model.LexiconEntry `json:"override,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("non-empty 'text' is required"))
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if utf8.RuneCountInString(req.Text) > 1000 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("preview text must be 1000 characters or fewer"))
		return
	}
	cleanVoice, cleanLang, err := validateVoiceConfig(req.Voice, req.Lang, req.Speed)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Voice = cleanVoice
	req.Lang = cleanLang
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%v|%s|%s|%.2f|%d", req.Text, req.Raw, req.Voice, req.Lang, req.Speed, time.Now().UnixNano())))
	fname := "say-" + hex.EncodeToString(sum[:8]) + ".wav"
	previewsDir := filepath.Join(dir, "out", "previews")
	outPath := filepath.Join(previewsDir, fname)
	res, err := s.Worker.Say(r.Context(), slug, req.Text, req.Raw, req.Voice, req.Lang, req.Speed, outPath, req.Override)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	prunePreviewDir(previewsDir, fname, 40)
	writeJSON(w, http.StatusOK, map[string]any{
		"phonemes":    res.Phonemes,
		"duration_ms": res.DurationMS,
		"audio_url":   fmt.Sprintf("/api/books/%s/preview/%s", slug, fname),
	})
}

func (s *Server) handleProof(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !s.requireExtractedEPUB(w, slug) {
		return
	}
	compare := r.URL.Query().Get("compare") != "false"
	fname := fmt.Sprintf("proof-%d.wav", time.Now().UnixNano())
	previewsDir := filepath.Join(dir, "out", "previews")
	outPath := filepath.Join(previewsDir, fname)
	res, err := s.Worker.Proof(r.Context(), slug, compare, outPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	prunePreviewDir(previewsDir, fname, 40)
	writeJSON(w, http.StatusOK, map[string]any{
		"duration_ms": res.DurationMS,
		"entries":     res.Entries,
		"audio_url":   fmt.Sprintf("/api/books/%s/preview/%s", slug, fname),
	})
}

func prunePreviewDir(dir, keepName string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= keep {
		return
	}
	type wavFile struct {
		name string
		path string
		mod  time.Time
	}
	wavs := make([]wavFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".wav") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		wavs = append(wavs, wavFile{name: e.Name(), path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
	}
	if len(wavs) <= keep {
		return
	}
	sort.Slice(wavs, func(i, j int) bool {
		if wavs[i].name == keepName {
			return true
		}
		if wavs[j].name == keepName {
			return false
		}
		return wavs[i].mod.After(wavs[j].mod)
	})
	for _, w := range wavs[keep:] {
		_ = os.Remove(w.path)
	}
}

func (s *Server) handlePreviewAudio(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	name := r.PathValue("name")
	if err := fsutil.ValidateSlug(name); err != nil || !strings.HasSuffix(name, ".wav") {
		http.NotFound(w, r)
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(dir, "out", "previews", name)
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

func (s *Server) handleStartPrep(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !s.ensureExtractableEPUB(w, slug) {
		return
	}
	if !s.Prep.Enabled() {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("Auto-Prep is not enabled (attach local worker or set VARROVOX_LLM_API_KEY)"))
		return
	}
	job, err := s.Jobs.Enqueue(slug, model.JobKindPrepAI, map[string]any{})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleListProposals(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	props, err := s.DB.ListProposals(slug)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposals": props})
}

func (s *Server) handleApplyProposal(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id := r.PathValue("id")
	var req struct {
		Action string `json:"action"` // accept | reject
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Action == "" {
		req.Action = "accept"
	}
	if err := s.Prep.ApplyProposal(slug, id, req.Action); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleApplyAllProposals(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Action string `json:"action"` // accept | reject
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Action == "" {
		req.Action = "accept"
	}
	applied, failed, err := s.Prep.ApplyAllPendingProposals(slug, req.Action)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	props, _ := s.DB.ListProposals(slug)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"applied":   applied,
		"failed":    failed,
		"proposals": props,
	})
}

func (s *Server) handleStartRender(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	if row, _ := s.DB.GetBook(slug); row != nil {
		if row.AudioSource == "imported" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("this book uses an imported audiobook; TTS generation is disabled to protect its audio"))
			return
		}
		if !row.HasEPUB {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("audio-only books cannot be synthesized with TTS"))
			return
		}
		if !s.ensureExtractableEPUB(w, slug) {
			return
		}
	}
	var req struct {
		Only     []int `json:"only"`
		Priority bool  `json:"priority"`
		AutoPrep bool  `json:"auto_prep"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !user.IsAdmin && !(len(req.Only) == 1 && req.Priority) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("only admins can queue bulk book renders"))
		return
	}
	if !user.IsAdmin && !s.requireExtractedEPUB(w, slug) {
		return
	}
	maxChapter := 0
	if row, _ := s.DB.GetBook(slug); row != nil && row.ChapterCount > 0 {
		maxChapter = row.ChapterCount
	}
	if !user.IsAdmin && maxChapter == 0 {
		writeErr(w, http.StatusConflict, fmt.Errorf("book has no extracted chapters ready to render yet"))
		return
	}
	for _, idx := range req.Only {
		if idx <= 0 || (maxChapter > 0 && idx > maxChapter) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid chapter index %d", idx))
			return
		}
	}
	s.renderMu.Lock()
	defer s.renderMu.Unlock()
	if len(req.Only) == 1 && req.Priority {
		targetCh := req.Only[0]
		if existing, aErr := s.DB.ListActiveJobsForSlugAndKind(slug, model.JobKindRender); aErr == nil {
			for _, j := range existing {
				var jp struct {
					Only []int `json:"only"`
				}
				_ = json.Unmarshal([]byte(j.ParamsJSON), &jp)
				// Deduplicate active single/targeted renders already covering targetCh,
				// while still allowing a priority chapter jump-start ahead of a background full-book render.
				for _, ch := range jp.Only {
					if ch == targetCh {
						writeJSON(w, http.StatusAccepted, sanitizeJobForUser(user, j))
						return
					}
				}
			}
		}
	}
	if !user.IsAdmin {
		if activeCount, cErr := s.DB.CountActiveJobsByKind(model.JobKindRender); cErr == nil && activeCount >= 4 {
			w.Header().Set("Retry-After", "15")
			writeErr(w, http.StatusTooManyRequests, fmt.Errorf("too many audio renders are already in progress; try again shortly"))
			return
		}
	}
	params := map[string]any{}
	if len(req.Only) > 0 {
		params["only"] = req.Only
	}
	if req.AutoPrep && user.IsAdmin {
		params["auto_prep"] = true
	}
	job, err := s.Jobs.EnqueueWithPriority(slug, model.JobKindRender, params, req.Priority)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, sanitizeJobForUser(user, *job))
}

func (s *Server) handleHotfix(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if row, _ := s.DB.GetBook(slug); row != nil && row.AudioSource == "imported" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("pronunciation hot-fixing is only available for TTS books"))
		return
	}
	var req struct {
		Mode         string                `json:"mode"` // lexicon | sentence | skip
		ChapterFile  string                `json:"chapter_file"`
		ChapterIndex int                   `json:"chapter_index"`
		SegID        string                `json:"seg_id"`
		Text         string                `json:"text"`
		LexiconEntry *library.LexiconEntry `json:"lexicon_entry"`
		Rerender     *bool                 `json:"rerender"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	switch req.Mode {
	case "lexicon":
		if req.LexiconEntry == nil || strings.TrimSpace(req.LexiconEntry.Word) == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("lexicon_entry with word is required"))
			return
		}
		if err := s.Lib.UpsertBookLexiconEntry(slug, *req.LexiconEntry); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	case "sentence":
		if req.ChapterFile == "" || req.SegID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("chapter_file and seg_id are required"))
			return
		}
		if _, err := s.Lib.PatchChapterScript(slug, req.ChapterFile, library.SentencePatch{
			SegID: req.SegID,
			Text:  req.Text,
		}); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	case "skip":
		if req.ChapterFile == "" || req.SegID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("chapter_file and seg_id are required"))
			return
		}
		if _, err := s.Lib.PatchChapterScript(slug, req.ChapterFile, library.SentencePatch{
			SegID: req.SegID,
			Skip:  true,
		}); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("mode must be 'lexicon', 'sentence', or 'skip'"))
		return
	}

	if req.SegID != "" {
		_ = s.DB.ResolveFlagsForSentence(slug, req.SegID)
		if s.Hub != nil {
			s.Hub.Publish("flags_updated", map[string]any{"slug": slug})
		}
	}

	wantRender := req.Rerender == nil || *req.Rerender
	if wantRender && req.ChapterIndex > 0 {
		if s.Jobs != nil {
			s.Jobs.CancelRepublishTimer(slug)
		}
		if s.markPublishedM4BStale(slug) && s.Hub != nil {
			s.Hub.Publish("library_updated", map[string]string{"slug": slug})
		}
	}

	var job *db.JobRow
	if wantRender && req.ChapterIndex > 0 {
		var err error
		job, err = s.Jobs.EnqueueWithPriority(slug, model.JobKindRender, map[string]any{
			"only":   []int{req.ChapterIndex},
			"hotfix": true,
		}, true)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":  true,
		"job": job,
	})
}
