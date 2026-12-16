package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
)

func (a *App) cmdAudio(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printAudioHelp()
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing audio subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "voices":
		return a.cmdAudioVoices(ctx, rest)
	case "scan":
		return a.cmdAudioScan(ctx, rest)
	case "prep":
		return a.cmdAudioPrep(ctx, rest)
	case "proposals":
		return a.cmdAudioProposals(ctx, rest)
	case "apply-proposal":
		return a.cmdAudioApplyProposal(ctx, rest)
	case "render":
		return a.cmdAudioRender(ctx, rest)
	case "align":
		return a.cmdAudioAlign(ctx, rest)
	case "hotfix":
		return a.cmdAudioHotfix(ctx, rest)
	case "package":
		return a.cmdAudioPackage(ctx, rest)
	case "revert-tts":
		return a.cmdAudioRevertTTS(ctx, rest)
	case "say":
		return a.cmdAudioSay(ctx, rest)
	case "proof":
		return a.cmdAudioProof(ctx, rest)
	default:
		if a.Global.Help {
			a.printAudioHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown audio subcommand %q", sub)}
	}
}

func (a *App) printAudioHelp() {
	fmt.Fprint(a.Out, `Usage: vv audio <subcommand> [flags] [args]

Subcommands:
  voices                  List available Kokoro TTS voices
  scan <slug>             View or run (--run) pronunciation pre-flight scan
  prep <slug>             Start Auto-Prep pronunciation proposals job
  proposals <slug>        List Auto-Prep proposals for a book
  apply-proposal <slug>   Accept or reject a proposal by ID
  render <slug>           Queue Kokoro TTS synthesis (--only 1,2 --priority --wait)
  align <slug...>         Queue forced alignment (--ready for all Ready-to-sync, --audio --epub --wait)
  hotfix <slug>           Fix a word pronunciation or sentence and incrementally re-render
  package <slug>          Package M4B / MP3 / Readaloud EPUB3 exports
  revert-tts <slug>       Revert an imported-audio book back to TTS mode
  say <slug> <text>       Synthesize a single preview line (--out file.wav)
  proof <slug>            Generate lexicon proof reel (--no-compare --out file.wav)
`)
}

func (a *App) cmdAudioVoices(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv audio voices")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var meta struct {
		Voices []model.VoiceOption `json:"voices"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/meta", nil, &meta); err != nil {
		return err
	}
	return a.emit(meta.Voices, func() error {
		rows := make([][]string, 0, len(meta.Voices))
		for _, v := range meta.Voices {
			rows = append(rows, []string{v.ID, v.Name, v.Lang, v.Gender, v.Label})
		}
		return a.emitTable([]string{"ID", "NAME", "LANG", "GENDER", "LABEL"}, rows)
	})
}

func (a *App) cmdAudioScan(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio scan")
	var run, wait bool
	var section string
	var limit int
	fs.Bool(&run, "run", "", false, "Trigger a fresh pronunciation scan job")
	fs.Bool(&wait, "wait", "", false, "Wait for scan job to complete (implies --run)")
	fs.String(&section, "section", "", "", "Filter scan report to one top-level section key (e.g. unknown, heteronyms)")
	fs.Int(&limit, "limit", "n", 0, "Cap array lengths in scan output to protect context budget")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio scan <slug> [--run] [--wait] [--section <key>] [--limit N]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio scan <slug> [flags]"}
	}
	slug := pos[0]
	c, _, err := a.client()
	if err != nil {
		return err
	}
	if run || wait {
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(slug)+"/scan", nil)
		}
		var job model.JobRow
		if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(slug)+"/scan", nil, &job); err != nil {
			return err
		}
		return a.handleMaybeWaitJob(ctx, c, &job, wait)
	}
	var report map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(slug)+"/scan", nil, &report); err != nil {
		return err
	}
	if section != "" {
		val, ok := report[section]
		if !ok && section == "unknowns" {
			val, ok = report["unknown"]
		}
		if !ok {
			return &CLIError{Code: ExitNotFound, Message: fmt.Sprintf("scan section %q not found", section)}
		}
		if limit > 0 {
			if arr, ok := val.([]any); ok && len(arr) > limit {
				val = arr[:limit]
			}
		}
		return a.emitJSON(val)
	}
	if limit > 0 {
		for k, v := range report {
			if arr, ok := v.([]any); ok && len(arr) > limit {
				report[k] = arr[:limit]
			}
		}
	}
	return a.emitJSON(report)
}

func (a *App) cmdAudioPrep(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio prep")
	var wait bool
	fs.Bool(&wait, "wait", "", false, "Wait for Auto-Prep job to finish")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio prep <slug> [--wait]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio prep <slug> [--wait]"}
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/prep", nil)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var job model.JobRow
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/prep", nil, &job); err != nil {
		return err
	}
	return a.handleMaybeWaitJob(ctx, c, &job, wait)
}

func (a *App) cmdAudioProposals(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv audio proposals <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio proposals <slug>"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res struct {
		Proposals []model.ProposalRow `json:"proposals"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(args[0])+"/proposals", nil, &res); err != nil {
		return err
	}
	return a.emit(res.Proposals, func() error {
		rows := make([][]string, 0, len(res.Proposals))
		for _, p := range res.Proposals {
			rows = append(rows, []string{p.ID, p.Kind, p.Status, truncate(p.Target, 24), truncate(p.Rationale, 40)})
		}
		return a.emitTable([]string{"ID", "KIND", "STATUS", "TARGET", "RATIONALE"}, rows)
	})
}

func (a *App) cmdAudioApplyProposal(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio apply-proposal")
	var accept, reject bool
	fs.Bool(&accept, "accept", "", false, "Accept and apply this proposal (default)")
	fs.Bool(&reject, "reject", "", false, "Reject this proposal")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio apply-proposal <slug> <proposal-id> [--accept | --reject]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 2 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio apply-proposal <slug> <proposal-id> [--accept | --reject]"}
	}
	if accept && reject {
		return &CLIError{Code: ExitUsage, Message: "cannot specify both --accept and --reject"}
	}
	action := "accept"
	if reject {
		action = "reject"
	}
	p := fmt.Sprintf("/api/books/%s/proposals/%s/apply", url.PathEscape(pos[0]), url.PathEscape(pos[1]))
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, p, map[string]string{"action": action})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, p, map[string]string{"action": action}, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Proposal %s: %s\n", pos[1], action)
		return nil
	})
}

func (a *App) cmdAudioRender(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio render")
	var onlyCSV string
	var priority, wait bool
	fs.String(&onlyCSV, "only", "", "", "Comma-separated 1-based chapter numbers to render (e.g. 1,2,3)")
	fs.Bool(&priority, "priority", "", false, "Enqueue with high priority (preempts background renders)")
	fs.Bool(&wait, "wait", "", false, "Wait for render job to finish")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio render <slug> [--only 1,2] [--priority] [--wait]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio render <slug> [flags]"}
	}
	var only []int
	for _, part := range parseCSV(onlyCSV) {
		n, err := strconv.Atoi(part)
		if err != nil || n <= 0 {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid chapter number %q in --only", part)}
		}
		only = append(only, n)
	}
	req := map[string]any{"priority": priority}
	if len(only) > 0 {
		req["only"] = only
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/render", req)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var job model.JobRow
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/render", req, &job); err != nil {
		return err
	}
	return a.handleMaybeWaitJob(ctx, c, &job, wait)
}

func (a *App) cmdAudioAlign(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio align")
	var audioFiles []string
	var epubFile, narrator string
	var allReady, force, noCache, wait bool
	fs.Bool(&allReady, "ready", "", false, "Queue alignment for all Ready-to-sync books")
	fs.StringSlice(&audioFiles, "audio", "", "Audiobook file to upload before aligning (repeatable; single-book only)")
	fs.String(&epubFile, "epub", "", "", "Ebook/document file to upload before aligning (single-book only)")
	fs.String(&narrator, "narrator", "", "", "Override narrator name (single-book only)")
	fs.Bool(&force, "force", "", false, "Force re-extract/re-align")
	fs.Bool(&noCache, "no-cache", "", false, "Ignore cached ASR transcript")
	fs.Bool(&wait, "wait", "", false, "Wait for alignment job to finish (single-book only)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage:\n  vv audio align <slug> [--audio <file>...] [--epub <file>] [--narrator <name>] [--force] [--no-cache] [--wait]\n  vv audio align --ready [--force] [--no-cache] [--dry-run]\n  vv audio align <slug1> <slug2>... [--force] [--no-cache] [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	isBulk := allReady || len(pos) > 1
	if !isBulk && len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio align (<slug...> | --ready) [flags]"}
	}
	if isBulk {
		if len(audioFiles) > 0 || epubFile != "" || narrator != "" || wait {
			return &CLIError{Code: ExitUsage, Message: "--audio, --epub, --narrator, and --wait are only supported for a single book"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		if a.Global.DryRun {
			var listResp struct {
				Books []model.BookRow `json:"books"`
			}
			if err := c.DoJSON(ctx, http.MethodGet, "/api/books", nil, &listResp); err != nil {
				return err
			}
			bySlug := make(map[string]model.BookRow, len(listResp.Books))
			for _, b := range listResp.Books {
				bySlug[b.Slug] = b
			}
			var preview []map[string]any
			if len(pos) > 0 {
				seen := map[string]bool{}
				for _, sl := range pos {
					if seen[sl] {
						continue
					}
					seen[sl] = true
					if b, ok := bySlug[sl]; ok && b.HasEPUB && b.HasExternalAudio && (force || !b.HasAlignment) {
						preview = append(preview, map[string]any{"slug": b.Slug, "title": b.Title, "author": b.Author})
					}
				}
			} else {
				for _, b := range listResp.Books {
					if model.IsBookReadyToSync(b) {
						preview = append(preview, map[string]any{"slug": b.Slug, "title": b.Title, "author": b.Author})
					}
				}
			}
			if preview == nil {
				preview = []map[string]any{}
			}
			return a.emit(map[string]any{"dry_run": true, "would_queue": len(preview), "books": preview}, func() error {
				if len(preview) == 0 {
					fmt.Fprintln(a.Out, "Dry run: no Ready-to-sync books to queue.")
					return nil
				}
				fmt.Fprintf(a.Out, "Dry run: would queue alignment for %d book(s):\n", len(preview))
				rows := make([][]string, 0, len(preview))
				for _, item := range preview {
					rows = append(rows, []string{fmt.Sprint(item["slug"]), truncate(fmt.Sprint(item["title"]), 42), truncate(fmt.Sprint(item["author"]), 28)})
				}
				return a.emitTable([]string{"SLUG", "TITLE", "AUTHOR"}, rows)
			})
		}
		req := map[string]any{
			"force": force,
		}
		if len(pos) > 0 {
			req["slugs"] = pos
		} else {
			req["all_ready"] = true
		}
		if noCache {
			req["use_cache"] = false
		}
		var res struct {
			OK            bool             `json:"ok"`
			Queued        int              `json:"queued"`
			AlreadyActive int              `json:"already_active"`
			AlreadySynced int              `json:"already_synced"`
			Skipped       int              `json:"skipped"`
			Jobs          []model.JobRow      `json:"jobs"`
			Errors        []map[string]any `json:"errors"`
		}
		if err := c.DoJSON(ctx, http.MethodPost, "/api/books/align-bulk", req, &res); err != nil {
			return err
		}
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "Queued %d alignment job(s)", res.Queued)
			var notes []string
			if res.AlreadyActive > 0 {
				notes = append(notes, fmt.Sprintf("%d already syncing", res.AlreadyActive))
			}
			if res.AlreadySynced > 0 {
				notes = append(notes, fmt.Sprintf("%d already synced", res.AlreadySynced))
			}
			if res.Skipped > 0 {
				notes = append(notes, fmt.Sprintf("%d skipped", res.Skipped))
			}
			if len(res.Errors) > 0 {
				notes = append(notes, fmt.Sprintf("%d failed to queue", len(res.Errors)))
			}
			if len(notes) > 0 {
				fmt.Fprintf(a.Out, " (%s)", strings.Join(notes, ", "))
			}
			fmt.Fprintln(a.Out, ".")
			return nil
		})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var uploadFiles []string
	uploadFiles = append(uploadFiles, audioFiles...)
	if epubFile != "" {
		uploadFiles = append(uploadFiles, epubFile)
	}
	req := map[string]any{
		"narrator": narrator,
		"force":    force,
	}
	if noCache {
		req["use_cache"] = false
	}
	if a.Global.DryRun {
		preview := map[string]any{"narrator": narrator, "force": force}
		if noCache {
			preview["use_cache"] = false
		}
		if len(uploadFiles) > 0 {
			preview["files"] = uploadFiles
		}
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/align", preview)
	}
	var uploadID string
	if len(uploadFiles) > 0 {
		uid, err := c.UploadChunkedSession(ctx, uploadFiles)
		if err != nil {
			return err
		}
		uploadID = uid
		req["upload_id"] = uid
	}
	var job model.JobRow
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/align", req, &job); err != nil {
		if uploadID != "" {
			_ = c.DoJSON(context.Background(), http.MethodDelete, "/api/uploads/"+url.PathEscape(uploadID), nil, nil)
		}
		return err
	}
	return a.handleMaybeWaitJob(ctx, c, &job, wait)
}

func (a *App) cmdAudioHotfix(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio hotfix")
	var word, ipa, respell, say, ph, example, note string
	var segID, text, chapterRef string
	var caseSens, skip, noRerender, wait bool
	fs.String(&word, "word", "", "", "Fix a word in the book lexicon (lexicon mode)")
	fs.String(&ipa, "ipa", "", "", "IPA pronunciation (flat or dialect map like 'b=...,a=...')")
	fs.String(&respell, "respell", "", "", "Human respelling (e.g. 'kuh-ZAHN')")
	fs.String(&say, "say", "", "", "Plain replacement text to speak")
	fs.String(&ph, "ph", "", "", "Raw Misaki phoneme string")
	fs.String(&example, "example", "", "", "Example sentence for proof reel")
	fs.String(&note, "note", "", "", "Optional note")
	fs.Bool(&caseSens, "case", "", false, "Case-sensitive word match")
	fs.String(&segID, "seg", "", "", "Segment ID (e.g. p003-s0012) for sentence/skip mode")
	fs.String(&text, "text", "", "", "Replacement sentence narration text (sentence mode)")
	fs.Bool(&skip, "skip", "", false, "Skip the specified --seg in narration (skip mode)")
	fs.String(&chapterRef, "chapter", "", "", "Chapter number (1-based) or chapter filename (e.g. 01-ch1.md)")
	fs.Bool(&noRerender, "no-rerender", "", false, "Update lexicon/script without queueing a chapter re-render")
	fs.Bool(&wait, "wait", "", false, "Wait for incremental chapter re-render job to finish")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio hotfix <slug> (--word <w> [pronunciation flags] | --seg <id> --text <str> | --seg <id> --skip) [--chapter <idx|file>] [--no-rerender] [--wait]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio hotfix <slug> [flags]"}
	}
	slug := pos[0]
	c, _, err := a.client()
	if err != nil {
		return err
	}

	req := map[string]any{}
	if noRerender {
		req["rerender"] = false
	} else {
		req["rerender"] = true
	}

	if chapterRef != "" {
		chIdx, chFile, err := resolveBookChapter(ctx, c, slug, chapterRef)
		if err != nil {
			return err
		}
		if chIdx > 0 {
			req["chapter_index"] = chIdx
		}
		if chFile != "" {
			req["chapter_file"] = chFile
		}
	}

	switch {
	case word != "":
		entry := buildLexiconEntry(word, ipa, respell, say, ph, example, note, caseSens)
		req["mode"] = "lexicon"
		req["lexicon_entry"] = entry
	case segID != "" && skip:
		req["mode"] = "skip"
		req["seg_id"] = segID
	case segID != "" && fs.Changed("text"):
		req["mode"] = "sentence"
		req["seg_id"] = segID
		req["text"] = text
	default:
		return &CLIError{Code: ExitUsage, Message: "specify --word <w>, or --seg <id> with --text <str> or --skip"}
	}

	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(slug)+"/hotfix", req)
	}
	var res struct {
		OK  bool       `json:"ok"`
		Job *model.JobRow `json:"job"`
	}
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(slug)+"/hotfix", req, &res); err != nil {
		return err
	}
	if res.Job == nil {
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "Hotfix applied to %s (no re-render queued)\n", slug)
			return nil
		})
	}
	return a.handleMaybeWaitJob(ctx, c, res.Job, wait)
}

func resolveBookChapter(ctx context.Context, c *Client, slug, ref string) (int, string, error) {
	var detail struct {
		Chapters []struct {
			Index int    `json:"index"`
			File  string `json:"file"`
		} `json:"chapters"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(slug), nil, &detail); err != nil {
		return 0, "", err
	}
	if idx, err := strconv.Atoi(strings.TrimSpace(ref)); err == nil && idx > 0 {
		for i, ch := range detail.Chapters {
			chIdx := ch.Index
			if chIdx == 0 {
				chIdx = i + 1
			}
			if chIdx == idx {
				return chIdx, ch.File, nil
			}
		}
		return idx, "", nil
	}
	for i, ch := range detail.Chapters {
		if ch.File == ref || strings.EqualFold(ch.File, ref) {
			chIdx := ch.Index
			if chIdx == 0 {
				chIdx = i + 1
			}
			return chIdx, ch.File, nil
		}
	}
	return 0, ref, nil
}

func (a *App) cmdAudioPackage(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio package")
	var mp3, noReadaloud, readaloudOnly, noPublish, autoExport, wait bool
	fs.Bool(&mp3, "mp3", "", false, "Also package per-chapter MP3 files")
	fs.Bool(&noReadaloud, "no-readaloud", "", false, "Skip Readaloud EPUB3 packaging")
	fs.Bool(&readaloudOnly, "readaloud-only", "", false, "Package Readaloud EPUB3 only (skip M4B and MP3)")
	fs.Bool(&noPublish, "no-publish", "", false, "Skip auto-publishing M4B to external library target")
	fs.Bool(&autoExport, "auto-export", "", false, "Copy outputs into server export directories")
	fs.Bool(&wait, "wait", "", false, "Wait for packaging job to finish")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio package <slug> [flags]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio package <slug> [flags]"}
	}
	req := map[string]any{
		"mp3":         mp3,
		"auto_export": autoExport,
	}
	if readaloudOnly {
		req["m4b"] = false
		req["mp3"] = false
		req["readaloud"] = true
	} else if noReadaloud {
		req["readaloud"] = false
	}
	if noPublish {
		req["publish"] = false
	}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/package", req)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var job model.JobRow
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/package", req, &job); err != nil {
		return err
	}
	return a.handleMaybeWaitJob(ctx, c, &job, wait)
}

func (a *App) cmdAudioRevertTTS(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv audio revert-tts <slug> [--dry-run]")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio revert-tts <slug>"}
	}
	slug := args[0]
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "method": http.MethodPost, "path": "/api/books/" + url.PathEscape(slug) + "/revert-tts"})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(slug)+"/revert-tts", nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Reverted %s to TTS mode\n", slug)
		return nil
	})
}

func (a *App) cmdAudioSay(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio say")
	var rawMode bool
	var voice, lang, outPath string
	var speed float64
	fs.Bool(&rawMode, "raw", "", false, "Skip lexicons when synthesizing")
	fs.String(&voice, "voice", "", "", "Override voice ID")
	fs.String(&lang, "lang", "", "", "Override language code")
	fs.Float(&speed, "speed", "", 0, "Override speech speed")
	fs.String(&outPath, "out", "o", "", "Download resulting preview WAV to local file path")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio say <slug> <text> [--raw] [--voice ...] [--out file.wav]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) < 2 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio say <slug> <text>"}
	}
	slug := pos[0]
	text := strings.Join(pos[1:], " ")
	req := map[string]any{"text": text, "raw": rawMode}
	if voice != "" {
		req["voice"] = voice
	}
	if lang != "" {
		req["lang"] = lang
	}
	if speed > 0 {
		req["speed"] = speed
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(slug)+"/say", req, &res); err != nil {
		return err
	}
	if outPath != "" {
		if audioURL, _ := res["audio_url"].(string); audioURL != "" {
			wav, _, _, err := c.DoRaw(ctx, http.MethodGet, audioURL, nil, "", nil)
			if err != nil {
				return err
			}
			if err := os.WriteFile(outPath, wav, 0o644); err != nil {
				return err
			}
			res["saved_to"] = outPath
		}
	}
	return a.emit(res, func() error {
		return a.emitKV([][2]string{
			{"Audio URL", fmt.Sprintf("%v", res["audio_url"])},
			{"Saved to", outPath},
		})
	})
}

func (a *App) cmdAudioProof(ctx context.Context, args []string) error {
	fs := NewFlagSet("audio proof")
	var noCompare bool
	var outPath string
	fs.Bool(&noCompare, "no-compare", "", false, "Only play fixed pronunciations (skip before/after comparison)")
	fs.String(&outPath, "out", "o", "", "Download resulting proof WAV to local file path")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv audio proof <slug> [--no-compare] [--out file.wav]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv audio proof <slug> [--no-compare] [--out file.wav]"}
	}
	p := "/api/books/" + url.PathEscape(pos[0]) + "/proof"
	if noCompare {
		p += "?compare=false"
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, p, nil, &res); err != nil {
		return err
	}
	if outPath != "" {
		if audioURL, _ := res["audio_url"].(string); audioURL != "" {
			wav, _, _, err := c.DoRaw(ctx, http.MethodGet, audioURL, nil, "", nil)
			if err != nil {
				return err
			}
			if err := os.WriteFile(outPath, wav, 0o644); err != nil {
				return err
			}
			res["saved_to"] = outPath
		}
	}
	return a.emit(res, func() error {
		return a.emitKV([][2]string{
			{"Audio URL", fmt.Sprintf("%v", res["audio_url"])},
			{"Saved to", outPath},
		})
	})
}

func (a *App) cmdLexicon(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printLexiconHelp()
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing lexicon subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdLexiconList(ctx, rest)
	case "get":
		return a.cmdLexiconGet(ctx, rest)
	case "set":
		return a.cmdLexiconSet(ctx, rest)
	case "remove":
		return a.cmdLexiconRemove(ctx, rest)
	case "recommended":
		return a.cmdLexiconRecommended(ctx, rest)
	default:
		if a.Global.Help {
			a.printLexiconHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown lexicon subcommand %q", sub)}
	}
}

func (a *App) printLexiconHelp() {
	fmt.Fprint(a.Out, `Usage: vv lexicon <subcommand> [flags] [args]

Subcommands:
  list                                   List shared topic lexicons
  get (<slug> | --shared <name>)         Read a book or shared lexicon
  set (<slug> | --shared <name>) <word>  Add or update a single word pronunciation entry
  remove (<slug> | --shared <name>) <w>  Remove a word pronunciation entry
  recommended <slug>                     List recommended shared lexicons for a book
`)
}

func (a *App) cmdLexiconList(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv lexicon list")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res struct {
		Lexicons []model.SharedLexiconSummary `json:"lexicons"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/lexicons", nil, &res); err != nil {
		return err
	}
	return a.emit(res.Lexicons, func() error {
		rows := make([][]string, 0, len(res.Lexicons))
		for _, l := range res.Lexicons {
			rows = append(rows, []string{l.Name, l.Lang, fmt.Sprintf("%d", l.Count)})
		}
		return a.emitTable([]string{"NAME", "LANG", "ENTRIES"}, rows)
	})
}

func (a *App) cmdLexiconGet(ctx context.Context, args []string) error {
	fs := NewFlagSet("lexicon get")
	var shared string
	fs.String(&shared, "shared", "", "", "Read shared lexicon by name instead of a book slug")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv lexicon get (<slug> | --shared <name>)\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	var p string
	if shared != "" {
		p = "/api/lexicons/" + url.PathEscape(shared)
	} else if len(pos) == 1 {
		p = "/api/books/" + url.PathEscape(pos[0]) + "/lexicon"
	} else {
		return &CLIError{Code: ExitUsage, Message: "usage: vv lexicon get (<slug> | --shared <name>)"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var doc model.LexiconDoc
	if err := c.DoJSON(ctx, http.MethodGet, p, nil, &doc); err != nil {
		return err
	}
	return a.emit(doc, func() error {
		rows := make([][]string, 0, len(doc.Entries))
		for _, e := range doc.Entries {
			pron := e.IPAStr
			if len(e.IPA) > 0 {
				var parts []string
				for k, v := range e.IPA {
					parts = append(parts, k+"="+v)
				}
				pron = strings.Join(parts, ",")
			}
			if pron == "" {
				pron = e.Respell
			}
			if pron == "" {
				pron = e.Say
			}
			if pron == "" {
				pron = e.PHStr
			}
			rows = append(rows, []string{e.Word, pron, truncate(e.Note, 36)})
		}
		return a.emitTable([]string{"WORD", "PRONUNCIATION", "NOTE"}, rows)
	})
}

func buildLexiconEntry(word, ipa, respell, say, ph, example, note string, caseSens bool) model.LexiconEntry {
	e := model.LexiconEntry{
		Word:    strings.TrimSpace(word),
		Respell: strings.TrimSpace(respell),
		Say:     strings.TrimSpace(say),
		Example: strings.TrimSpace(example),
		Note:    strings.TrimSpace(note),
		Case:    caseSens,
	}
	if ipa = strings.TrimSpace(ipa); ipa != "" {
		if m, ok := parseDialectMap(ipa); ok {
			e.IPA = m
		} else {
			e.IPAStr = ipa
		}
	}
	if ph = strings.TrimSpace(ph); ph != "" {
		if m, ok := parseDialectMap(ph); ok {
			e.PH = m
		} else {
			e.PHStr = ph
		}
	}
	return e
}

// parseDialectMap parses comma-separated dialect entries like "b=kəˈzɑːn,a=kəˈzæn".
func parseDialectMap(s string) (map[string]string, bool) {
	if !strings.Contains(s, "=") {
		return nil, false
	}
	m := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return nil, false
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || len(k) > 8 || v == "" {
			return nil, false
		}
		m[k] = v
	}
	return m, len(m) > 0
}

func (a *App) cmdLexiconSet(ctx context.Context, args []string) error {
	fs := NewFlagSet("lexicon set")
	var shared, ipa, respell, say, ph, example, note string
	var caseSens bool
	fs.String(&shared, "shared", "", "", "Update shared topic lexicon by name (creates if missing)")
	fs.String(&ipa, "ipa", "", "", "IPA pronunciation (flat string or dialect map 'b=...,a=...')")
	fs.String(&respell, "respell", "", "", "Human respelling")
	fs.String(&say, "say", "", "", "Plain replacement words")
	fs.String(&ph, "ph", "", "", "Misaki phoneme string (or dialect map)")
	fs.String(&example, "example", "", "", "Example sentence for proof reel")
	fs.String(&note, "note", "", "", "Optional note")
	fs.Bool(&caseSens, "case", "", false, "Case-sensitive match")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv lexicon set (<slug> | --shared <name>) <word> [--ipa ... | --respell ... | --say ... | --ph ...] [--example ...] [--note ...] [--case] [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	var p, word string
	if shared != "" {
		if len(pos) != 1 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv lexicon set --shared <name> <word> [flags]"}
		}
		p = "/api/lexicons/" + url.PathEscape(shared)
		word = pos[0]
	} else {
		if len(pos) != 2 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv lexicon set <slug> <word> [flags]"}
		}
		p = "/api/books/" + url.PathEscape(pos[0]) + "/lexicon"
		word = pos[1]
	}
	if ipa == "" && respell == "" && say == "" && ph == "" {
		return &CLIError{Code: ExitUsage, Message: "specify at least one of --ipa, --respell, --say, or --ph"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var doc model.LexiconDoc
	if err := c.DoJSON(ctx, http.MethodGet, p, nil, &doc); err != nil {
		// Allow creating a brand-new shared lexicon cleanly on 404.
		if shared != "" && ExitCodeForError(err) == ExitNotFound {
			doc = model.LexiconDoc{Name: shared, Entries: []model.LexiconEntry{}}
		} else {
			return err
		}
	}
	nextEntry := buildLexiconEntry(word, ipa, respell, say, ph, example, note, caseSens)
	replaced := false
	for i := range doc.Entries {
		if strings.EqualFold(strings.TrimSpace(doc.Entries[i].Word), nextEntry.Word) {
			doc.Entries[i] = nextEntry
			replaced = true
			break
		}
	}
	if !replaced {
		doc.Entries = append(doc.Entries, nextEntry)
	}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{
			"dry_run":  true,
			"path":     p,
			"replaced": replaced,
			"entry":    nextEntry,
		})
	}
	if err := c.DoJSON(ctx, http.MethodPut, p, doc, nil); err != nil {
		return err
	}
	out := map[string]any{"ok": true, "replaced": replaced, "entry": nextEntry}
	return a.emit(out, func() error {
		verb := "Added"
		if replaced {
			verb = "Updated"
		}
		fmt.Fprintf(a.Out, "%s lexicon entry %q\n", verb, nextEntry.Word)
		return nil
	})
}

func (a *App) cmdLexiconRemove(ctx context.Context, args []string) error {
	fs := NewFlagSet("lexicon remove")
	var shared string
	fs.String(&shared, "shared", "", "", "Remove from shared topic lexicon by name")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv lexicon remove (<slug> | --shared <name>) <word> [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	var p, word string
	if shared != "" {
		if len(pos) != 1 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv lexicon remove --shared <name> <word>"}
		}
		p = "/api/lexicons/" + url.PathEscape(shared)
		word = pos[0]
	} else {
		if len(pos) != 2 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv lexicon remove <slug> <word>"}
		}
		p = "/api/books/" + url.PathEscape(pos[0]) + "/lexicon"
		word = pos[1]
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var doc model.LexiconDoc
	if err := c.DoJSON(ctx, http.MethodGet, p, nil, &doc); err != nil {
		return err
	}
	filtered := make([]model.LexiconEntry, 0, len(doc.Entries))
	removed := false
	for _, e := range doc.Entries {
		if strings.EqualFold(strings.TrimSpace(e.Word), strings.TrimSpace(word)) {
			removed = true
			continue
		}
		filtered = append(filtered, e)
	}
	if !removed {
		return &CLIError{Code: ExitNotFound, Message: fmt.Sprintf("word %q not found in lexicon", word)}
	}
	doc.Entries = filtered
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "path": p, "removed": word})
	}
	if err := c.DoJSON(ctx, http.MethodPut, p, doc, nil); err != nil {
		return err
	}
	return a.emit(map[string]any{"ok": true, "removed": word}, func() error {
		fmt.Fprintf(a.Out, "Removed %q from lexicon\n", word)
		return nil
	})
}

func (a *App) cmdLexiconRecommended(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv lexicon recommended <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv lexicon recommended <slug>"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/books/"+url.PathEscape(args[0])+"/recommended-lexicons", nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

func (a *App) cmdScript(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Out, "Usage: vv script (get <slug> <chapter-file> [--raw] | patch <slug> <chapter-file> --seg <id> (--text <str> | --skip | --restore))\n")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing script subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "get":
		fs := NewFlagSet("script get")
		var raw bool
		fs.Bool(&raw, "raw", "", false, "Include raw_script markdown in output")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv script get <slug> <chapter-file> [--raw]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 2 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv script get <slug> <chapter-file> [--raw]"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var view map[string]any
		p := fmt.Sprintf("/api/books/%s/chapters/%s/script", url.PathEscape(pos[0]), url.PathEscape(pos[1]))
		if err := c.DoJSON(ctx, http.MethodGet, p, nil, &view); err != nil {
			return err
		}
		if !raw {
			delete(view, "raw_script")
		}
		return a.emitJSON(view)

	case "patch":
		fs := NewFlagSet("script patch")
		var segID, text string
		var skip, restore bool
		fs.String(&segID, "seg", "", "", "Segment ID (e.g. p001-s0002) (required)")
		fs.String(&text, "text", "", "", "Replacement spoken text")
		fs.Bool(&skip, "skip", "", false, "Mark segment as skipped")
		fs.Bool(&restore, "restore", "", false, "Restore segment back to original source text")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv script patch <slug> <chapter-file> --seg <id> (--text <str> | --skip | --restore)\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 2 || strings.TrimSpace(segID) == "" {
			return &CLIError{Code: ExitUsage, Message: "usage: vv script patch <slug> <chapter-file> --seg <id> (--text <str> | --skip | --restore)"}
		}
		patch := model.SentencePatch{SegID: strings.TrimSpace(segID), Text: text, Skip: skip, Restore: restore}
		if !fs.Changed("text") && !skip && !restore {
			return &CLIError{Code: ExitUsage, Message: "specify one of --text, --skip, or --restore"}
		}
		p := fmt.Sprintf("/api/books/%s/chapters/%s/script", url.PathEscape(pos[0]), url.PathEscape(pos[1]))
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPatch, p, patch)
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var view map[string]any
		if err := c.DoJSON(ctx, http.MethodPatch, p, patch, &view); err != nil {
			return err
		}
		delete(view, "raw_script")
		return a.emitJSON(view)

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown script subcommand %q", sub)}
	}
}
