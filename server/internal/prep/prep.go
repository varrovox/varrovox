package prep

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type LLMConfig struct {
	Provider string
	APIKey   string
	Model    string
	BaseURL  string
}

type Service struct {
	LLM        LLMConfig
	Lib        *library.Service
	DB         *db.DB
	Worker     worker.ConversionWorker
	HTTPClient *http.Client
}

func (s *Service) httpClient() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return &http.Client{
		Timeout: 120 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirects are not allowed for LLM API requests")
		},
	}
}

type localAvailabilityChecker interface {
	LocalAvailable() bool
}

func (s *Service) localWorkerAvailable() bool {
	if s.Worker == nil {
		return false
	}
	if chk, ok := s.Worker.(localAvailabilityChecker); ok {
		return chk.LocalAvailable()
	}
	return true
}

// Provider returns the active Auto-Prep backend ("local", "anthropic", "openai", or "" if disabled).
func (s *Service) Provider() string {
	p := strings.ToLower(strings.TrimSpace(s.LLM.Provider))
	switch p {
	case "off", "none", "disabled":
		return ""
	case "local":
		if s.localWorkerAvailable() {
			return "local"
		}
		return ""
	}
	if s.LLM.APIKey != "" {
		if p != "" {
			return p
		}
		return "anthropic"
	}
	if s.LLM.BaseURL != "" && p == "openai" {
		return "openai"
	}
	if p == "" && s.localWorkerAvailable() {
		return "local"
	}
	return ""
}

func (s *Service) Enabled() bool {
	return s.Provider() != ""
}

type llmLexiconProposal struct {
	model.LexiconEntry
	Rationale string `json:"rationale,omitempty"`
}

type llmProposalResponse struct {
	Lexicon       []llmLexiconProposal `json:"lexicon"`
	SentenceEdits []struct {
		ChapterFile string `json:"chapter_file"`
		SentenceID  string `json:"sentence_id"`
		NewText     string `json:"new_text"`
		Rationale   string `json:"rationale,omitempty"`
	} `json:"sentence_edits"`
	SentenceSkips []struct {
		ChapterFile string `json:"chapter_file"`
		SentenceID  string `json:"sentence_id"`
		Rationale   string `json:"rationale,omitempty"`
	} `json:"sentence_skips"`
}

func (s *Service) GenerateProposalsWithProgress(ctx context.Context, slug string, onProgress worker.ProgressFunc) ([]db.ProposalRow, error) {
	provider := s.Provider()
	if provider == "" {
		return nil, errors.New("Auto-Prep is not enabled (attach local worker or set VARROVOX_LLM_API_KEY)")
	}

	var parsed llmProposalResponse
	if provider == "local" {
		raw, err := s.Worker.Prep(ctx, slug, onProgress)
		if err != nil {
			return nil, fmt.Errorf("local prep failed: %w", err)
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("local prep returned invalid JSON: %w", err)
		}
	} else {
		dir, err := s.Lib.BookDir(slug)
		if err != nil {
			return nil, err
		}
		scanPath := filepath.Join(dir, "scan.json")
		scanBytes, err := os.ReadFile(scanPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && s.Worker != nil {
				if onProgress != nil {
					onProgress(map[string]any{"pct": 10.0, "msg": "Scanning book before suggesting fixes…"})
				}
				if _, scanErr := s.Worker.Scan(ctx, slug); scanErr != nil {
					return nil, fmt.Errorf("auto-scan before prep failed: %w", scanErr)
				}
				scanBytes, err = os.ReadFile(scanPath)
			}
			if err != nil {
				return nil, fmt.Errorf("read scan.json: %w", err)
			}
		}
		detail, err := s.Lib.GetBookDetail(slug)
		if err != nil {
			return nil, err
		}

		var scanDoc map[string]any
		if err := json.Unmarshal(scanBytes, &scanDoc); err != nil {
			return nil, fmt.Errorf("parse scan.json: %w", err)
		}

		compact := buildCompactScanPayload(detail, scanDoc)
		promptBytes, _ := json.MarshalIndent(compact, "", "  ")

		systemPrompt := `You are an audiobook narration director preparing a pronunciation and script cleanup plan for Kokoro TTS (Misaki G2P).
Given a compact scan report of a book (unknown words, heteronyms with context, numbers/acronyms, and figure references), propose ONLY high-confidence, useful fixes:
1. "lexicon": proper nouns, foreign terms, or domain vocabulary mispronounced by espeak. Provide canonical IPA keyed by dialect (e.g. {"b": "ˈnɪkləs", "a": "ˈnɪkləs"}) using IPA ɡ (U+0261, never ASCII g), plus a human "respell" (e.g. "NICK-lus") and a short "example" sentence.
2. "sentence_edits": specific sentence_ids where a heteronym needs an inline Misaki fix or an abbreviation/figure marker like "(1)" should be cleaned for spoken flow.
3. "sentence_skips": specific sentence_ids that are visual-only figure labels, page numbers, or half-title noise that should be skipped in audio.

Return ONLY valid JSON matching:
{
  "lexicon": [{"word": "...", "ipa": {"b": "...", "a": "..."}, "respell": "...", "say": "", "case": false, "example": "...", "rationale": "..."}],
  "sentence_edits": [{"chapter_file": "...", "sentence_id": "p004-s0012", "new_text": "...", "rationale": "..."}],
  "sentence_skips": [{"chapter_file": "...", "sentence_id": "p004-s0099", "rationale": "..."}]
}`

		userPrompt := "Book scan data:\n" + string(promptBytes)
		rawJSON, err := s.callLLM(ctx, systemPrompt, userPrompt)
		if err != nil {
			return nil, err
		}

		cleaned := extractJSONBlock(rawJSON)
		if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
			return nil, fmt.Errorf("LLM returned invalid JSON: %w", err)
		}
	}

	rows := make([]db.ProposalRow, 0, len(parsed.Lexicon)+len(parsed.SentenceEdits)+len(parsed.SentenceSkips))
	for _, item := range parsed.Lexicon {
		if strings.TrimSpace(item.Word) == "" {
			continue
		}
		entry := item.LexiconEntry
		if entry.Note == "" {
			entry.Note = item.Rationale
		}
		pb, _ := json.Marshal(entry)
		rows = append(rows, db.ProposalRow{
			ID:          uuid.NewString(),
			BookSlug:    slug,
			Kind:        "lexicon",
			Target:      item.Word,
			PayloadJSON: string(pb),
			Rationale:   item.Rationale,
			Status:      "pending",
		})
	}
	for _, ed := range parsed.SentenceEdits {
		if ed.SentenceID == "" || ed.ChapterFile == "" {
			continue
		}
		pb, _ := json.Marshal(ed)
		rows = append(rows, db.ProposalRow{
			ID:          uuid.NewString(),
			BookSlug:    slug,
			Kind:        "sentence_edit",
			Target:      ed.SentenceID,
			PayloadJSON: string(pb),
			Rationale:   ed.Rationale,
			Status:      "pending",
		})
	}
	for _, sk := range parsed.SentenceSkips {
		if sk.SentenceID == "" || sk.ChapterFile == "" {
			continue
		}
		pb, _ := json.Marshal(sk)
		rows = append(rows, db.ProposalRow{
			ID:          uuid.NewString(),
			BookSlug:    slug,
			Kind:        "sentence_skip",
			Target:      sk.SentenceID,
			PayloadJSON: string(pb),
			Rationale:   sk.Rationale,
			Status:      "pending",
		})
	}

	if err := s.DB.ReplacePendingProposals(slug, rows); err != nil {
		return nil, err
	}
	return s.DB.ListProposals(slug)
}

func (s *Service) ApplyProposal(slug, proposalID, action string) error {
	if action != "accept" && action != "reject" {
		return fmt.Errorf("invalid action %q (expected 'accept' or 'reject')", action)
	}
	p, err := s.DB.GetProposal(proposalID)
	if err != nil || p == nil || p.BookSlug != slug {
		return fmt.Errorf("proposal %q not found", proposalID)
	}
	if p.Status != "pending" {
		return fmt.Errorf("proposal %q is already %s", proposalID, p.Status)
	}
	if action == "reject" {
		return s.DB.SetProposalStatus(proposalID, "rejected")
	}
	switch p.Kind {
	case "lexicon":
		var entry library.LexiconEntry
		if err := json.Unmarshal([]byte(p.PayloadJSON), &entry); err != nil {
			return err
		}
		if err := s.Lib.UpsertBookLexiconEntry(slug, entry); err != nil {
			return err
		}
	case "sentence_edit":
		var ed struct {
			ChapterFile string `json:"chapter_file"`
			SentenceID  string `json:"sentence_id"`
			NewText     string `json:"new_text"`
		}
		if err := json.Unmarshal([]byte(p.PayloadJSON), &ed); err != nil {
			return err
		}
		if _, err := s.Lib.PatchChapterScript(slug, ed.ChapterFile, library.SentencePatch{
			SegID: ed.SentenceID,
			Text:  ed.NewText,
		}); err != nil {
			return err
		}
	case "sentence_skip":
		var sk struct {
			ChapterFile string `json:"chapter_file"`
			SentenceID  string `json:"sentence_id"`
		}
		if err := json.Unmarshal([]byte(p.PayloadJSON), &sk); err != nil {
			return err
		}
		if _, err := s.Lib.PatchChapterScript(slug, sk.ChapterFile, library.SentencePatch{
			SegID: sk.SentenceID,
			Skip:  true,
		}); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown proposal kind %q", p.Kind)
	}
	return s.DB.SetProposalStatus(proposalID, "accepted")
}

func (s *Service) ApplyAllPendingProposals(slug, action string) (applied int, failed int, err error) {
	if action != "accept" && action != "reject" {
		return 0, 0, fmt.Errorf("invalid action %q (expected 'accept' or 'reject')", action)
	}
	props, err := s.DB.ListProposals(slug)
	if err != nil {
		return 0, 0, err
	}
	for _, p := range props {
		if p.Status != "pending" {
			continue
		}
		if aErr := s.ApplyProposal(slug, p.ID, action); aErr != nil {
			failed++
		} else {
			applied++
		}
	}
	return applied, failed, nil
}

func buildCompactScanPayload(detail *library.BookDetail, scanDoc map[string]any) map[string]any {
	excluded := library.DetectBackmatterChapters(detail.Config.Chapters)

	filterOccurrences := func(items []any, limit int, maxOcc int) []any {
		out := make([]any, 0, limit)
		for _, it := range items {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			var keptOccs []any
			if rawOccs, ok := m["occurrences"].([]any); ok && len(rawOccs) > 0 {
				for _, o := range rawOccs {
					om, _ := o.(map[string]any)
					ch, _ := om["chapter_file"].(string)
					if len(excluded) > 0 && ch != "" && excluded[ch] {
						continue
					}
					keptOccs = append(keptOccs, o)
				}
				if len(keptOccs) == 0 {
					continue
				}
			}
			cp := map[string]any{}
			for k, v := range m {
				if k == "occurrences" && keptOccs != nil {
					if len(keptOccs) > maxOcc {
						cp[k] = keptOccs[:maxOcc]
					} else {
						cp[k] = keptOccs
					}
					continue
				}
				if k == "count" && keptOccs != nil && len(excluded) > 0 {
					cp[k] = len(keptOccs)
					continue
				}
				cp[k] = v
			}
			out = append(out, cp)
			if len(out) >= limit {
				break
			}
		}
		return out
	}

	filterChapterItems := func(key string, limit int) []any {
		arr, _ := scanDoc[key].([]any)
		out := make([]any, 0, limit)
		for _, it := range arr {
			if len(excluded) > 0 {
				if m, ok := it.(map[string]any); ok {
					if ch, _ := m["chapter_file"].(string); ch != "" && excluded[ch] {
						continue
					}
				}
			}
			out = append(out, it)
			if len(out) >= limit {
				break
			}
		}
		return out
	}

	filterHeteronyms := func(items []any, limit int) []any {
		out := make([]any, 0, min(len(items), limit))
		for _, it := range items {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			if len(excluded) == 0 {
				out = append(out, m)
				if len(out) >= limit {
					break
				}
				continue
			}
			// scan.json heteronyms carry nested variants[].occurrences[].chapter_file;
			// also handle flat occurrences[] defensively.
			if rawVars, ok := m["variants"].([]any); ok && len(rawVars) > 0 {
				keptVars := make([]any, 0, len(rawVars))
				for _, rv := range rawVars {
					vm, ok := rv.(map[string]any)
					if !ok {
						continue
					}
					rawOccs, hasOccs := vm["occurrences"].([]any)
					if !hasOccs || len(rawOccs) == 0 {
						keptVars = append(keptVars, vm)
						continue
					}
					keptOccs := make([]any, 0, len(rawOccs))
					for _, o := range rawOccs {
						om, _ := o.(map[string]any)
						ch, _ := om["chapter_file"].(string)
						if ch != "" && excluded[ch] {
							continue
						}
						keptOccs = append(keptOccs, o)
					}
					if len(keptOccs) == 0 {
						continue
					}
					vcp := make(map[string]any, len(vm))
					for k, v := range vm {
						switch k {
						case "occurrences":
							vcp[k] = keptOccs
						case "count":
							vcp[k] = len(keptOccs)
						default:
							vcp[k] = v
						}
					}
					keptVars = append(keptVars, vcp)
				}
				if len(keptVars) == 0 {
					continue
				}
				cp := make(map[string]any, len(m))
				for k, v := range m {
					if k == "variants" {
						cp[k] = keptVars
					} else {
						cp[k] = v
					}
				}
				out = append(out, cp)
			} else if rawOccs, ok := m["occurrences"].([]any); ok && len(rawOccs) > 0 {
				keptOccs := make([]any, 0, len(rawOccs))
				for _, o := range rawOccs {
					om, _ := o.(map[string]any)
					ch, _ := om["chapter_file"].(string)
					if ch != "" && excluded[ch] {
						continue
					}
					keptOccs = append(keptOccs, o)
				}
				if len(keptOccs) == 0 {
					continue
				}
				cp := make(map[string]any, len(m))
				for k, v := range m {
					switch k {
					case "occurrences":
						cp[k] = keptOccs
					case "count":
						cp[k] = len(keptOccs)
					default:
						cp[k] = v
					}
				}
				out = append(out, cp)
			} else {
				out = append(out, m)
			}
			if len(out) >= limit {
				break
			}
		}
		return out
	}

	unknownRaw, _ := scanDoc["unknown"].([]any)
	hetRaw, _ := scanDoc["heteronyms"].([]any)

	return map[string]any{
		"book": map[string]any{
			"title":    detail.Config.Title,
			"author":   detail.Config.Author,
			"genre":    detail.Config.Genre,
			"lang":     detail.Config.Lang,
			"voice":    detail.Config.Voice,
			"lexicons": detail.Config.Lexicons,
		},
		"unknown":    filterOccurrences(unknownRaw, 60, 2),
		"heteronyms": filterHeteronyms(hetRaw, 35),
		"refs":       filterChapterItems("refs", 40),
		"symbols":    filterChapterItems("symbols", 30),
	}
}

func (s *Service) postLLMJSON(ctx context.Context, endpoint string, headers map[string]string, reqBody any, label string) ([]byte, error) {
	const maxLLMRespBytes = 8 << 20
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLLMRespBytes))
	if err != nil {
		return nil, fmt.Errorf("read %s response: %w", label, err)
	}
	if resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 512 {
			snippet = snippet[:512] + "…"
		}
		return nil, fmt.Errorf("%s API %d: %s", label, resp.StatusCode, snippet)
	}
	return raw, nil
}

func (s *Service) callLLM(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	provider := s.Provider()
	if provider == "anthropic" {
		base := strings.TrimRight(s.LLM.BaseURL, "/")
		if base == "" {
			base = "https://api.anthropic.com"
		}
		modelName := s.LLM.Model
		if modelName == "" {
			modelName = "claude-sonnet-4-20250514"
		}
		reqBody := map[string]any{
			"model":      modelName,
			"max_tokens": 8192,
			"system":     systemPrompt,
			"messages":   []map[string]string{{"role": "user", "content": userPrompt}},
		}
		headers := map[string]string{
			"x-api-key":         s.LLM.APIKey,
			"anthropic-version": "2023-06-01",
		}
		raw, err := s.postLLMJSON(ctx, base+"/v1/messages", headers, reqBody, "anthropic")
		if err != nil {
			return "", err
		}
		var parsed struct {
			StopReason string `json:"stop_reason"`
			Content    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return "", err
		}
		if parsed.StopReason == "max_tokens" {
			return "", errors.New("anthropic response was truncated at max_tokens")
		}
		for _, c := range parsed.Content {
			if c.Type == "text" {
				return c.Text, nil
			}
		}
		return "", errors.New("empty anthropic response")
	}

	// OpenAI-compatible endpoint (OpenAI, OpenRouter, Ollama, vLLM, etc.).
	base := strings.TrimRight(s.LLM.BaseURL, "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	modelName := s.LLM.Model
	if modelName == "" {
		modelName = "gpt-4o-mini"
	}
	reqBody := map[string]any{
		"model": modelName,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	if s.LLM.BaseURL == "" || strings.Contains(strings.ToLower(base), "openai.com") {
		reqBody["response_format"] = map[string]string{"type": "json_object"}
	}
	headers := map[string]string{}
	if s.LLM.APIKey != "" {
		headers["Authorization"] = "Bearer " + s.LLM.APIKey
	}
	raw, err := s.postLLMJSON(ctx, base+"/chat/completions", headers, reqBody, "openai-compatible")
	if err != nil {
		return "", err
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("empty LLM choices")
	}
	return parsed.Choices[0].Message.Content, nil
}

func extractJSONBlock(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if idx := strings.Index(s, "\n"); idx != -1 {
			s = s[idx+1:]
		}
		if end := strings.LastIndex(s, "```"); end != -1 {
			s = s[:end]
		}
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return strings.TrimSpace(s)
}
