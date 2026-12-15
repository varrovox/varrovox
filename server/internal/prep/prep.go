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

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type Service struct {
	Cfg        config.Config
	Lib        *library.Service
	DB         *db.DB
	Worker     worker.ConversionWorker
	HTTPClient *http.Client
}

func (s *Service) httpClient() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return &http.Client{Timeout: 120 * time.Second}
}

// Provider returns the active Auto-Prep backend ("local", "anthropic", "openai", or "" if disabled).
func (s *Service) Provider() string {
	p := strings.ToLower(strings.TrimSpace(s.Cfg.LLMProvider))
	switch p {
	case "off", "none", "disabled":
		return ""
	case "local":
		if s.Worker != nil {
			return "local"
		}
		return ""
	}
	if s.Cfg.LLMAPIKey != "" {
		if p != "" {
			return p
		}
		return "anthropic"
	}
	if s.Cfg.LLMBaseURL != "" && p == "openai" {
		return "openai"
	}
	if p == "" && s.Worker != nil {
		return "local"
	}
	return ""
}

func (s *Service) Enabled() bool {
	return s.Provider() != ""
}

type llmProposalResponse struct {
	Lexicon []struct {
		Word      string            `json:"word"`
		IPA       map[string]string `json:"ipa,omitempty"`
		IPAStr    string            `json:"ipa_str,omitempty"`
		Respell   string            `json:"respell,omitempty"`
		Say       string            `json:"say,omitempty"`
		Case      bool              `json:"case,omitempty"`
		Example   string            `json:"example,omitempty"`
		Rationale string            `json:"rationale,omitempty"`
	} `json:"lexicon"`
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

func (s *Service) GenerateProposals(ctx context.Context, slug string) ([]db.ProposalRow, error) {
	return s.GenerateProposalsWithProgress(ctx, slug, nil)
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

		// Build compact prompt payload (never sends full book prose)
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
		entry := library.LexiconEntry{
			Word:    item.Word,
			IPA:     item.IPA,
			IPAStr:  item.IPAStr,
			Respell: item.Respell,
			Say:     item.Say,
			Case:    item.Case,
			Example: item.Example,
			Note:    item.Rationale,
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

// ApplyAllPendingProposals applies all pending proposals for a book in a single pass.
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

	unknownRaw, _ := scanDoc["unknown"].([]any)
	hetRaw, _ := scanDoc["heteronyms"].([]any)
	if len(hetRaw) > 35 {
		hetRaw = hetRaw[:35]
	}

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
		"heteronyms": hetRaw,
		"refs":       filterChapterItems("refs", 40),
		"symbols":    filterChapterItems("symbols", 30),
	}
}

func (s *Service) callLLM(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	client := s.httpClient()
	provider := strings.ToLower(s.Cfg.LLMProvider)
	if provider == "" {
		provider = "anthropic"
	}

	const maxLLMRespBytes = 8 << 20

	if provider == "anthropic" {
		base := strings.TrimRight(s.Cfg.LLMBaseURL, "/")
		if base == "" {
			base = "https://api.anthropic.com"
		}
		model := s.Cfg.LLMModel
		if model == "" {
			model = "claude-sonnet-4-20250514"
		}
		body, _ := json.Marshal(map[string]any{
			"model":      model,
			"max_tokens": 8192,
			"system":     systemPrompt,
			"messages":   []map[string]string{{"role": "user", "content": userPrompt}},
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/messages", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", s.Cfg.LLMAPIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLLMRespBytes))
		if err != nil {
			return "", fmt.Errorf("read anthropic response: %w", err)
		}
		if resp.StatusCode >= 300 {
			return "", fmt.Errorf("anthropic API %d: %s", resp.StatusCode, string(raw))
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

	// OpenAI-compatible endpoint (OpenAI, OpenRouter, Ollama, vLLM, etc.)
	base := strings.TrimRight(s.Cfg.LLMBaseURL, "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	model := s.Cfg.LLMModel
	if model == "" {
		model = "gpt-4o-mini"
	}
	reqBody := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	if s.Cfg.LLMBaseURL == "" || strings.Contains(strings.ToLower(base), "openai.com") {
		reqBody["response_format"] = map[string]string{"type": "json_object"}
	}
	body, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.Cfg.LLMAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.Cfg.LLMAPIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLLMRespBytes))
	if err != nil {
		return "", fmt.Errorf("read openai-compatible response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("openai-compatible API %d: %s", resp.StatusCode, string(raw))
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
