package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/varrovox/varrovox/server/internal/db"
)

// --- External Libraries ---

func (a *App) cmdLibraries(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printLibrariesHelp()
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing libraries subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdLibrariesList(ctx, rest)
	case "scan":
		return a.cmdLibrariesScan(ctx, rest)
	case "cleanup":
		return a.cmdLibrariesSimpleGET(ctx, "/api/libraries/cleanup", rest)
	case "matches":
		return a.cmdLibrariesMatches(ctx, rest)
	case "accept-match":
		return a.cmdLibrariesMatchAction(ctx, rest, "accept")
	case "dismiss-match":
		return a.cmdLibrariesMatchAction(ctx, rest, "dismiss")
	case "accept-all-matches":
		return a.cmdLibrariesAcceptAllMatches(ctx, rest)
	case "hidden":
		return a.cmdLibrariesSimpleGET(ctx, "/api/libraries/hidden", rest)
	case "reorganize":
		return a.cmdLibrariesReorganize(ctx, rest)
	default:
		if a.Global.Help {
			a.printLibrariesHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown libraries subcommand %q", sub)}
	}
}

func (a *App) printLibrariesHelp() {
	fmt.Fprint(a.Out, `Usage: vv libraries <subcommand> [flags] [args]

Subcommands:
  list                  List external library roots and settings
  scan                  Trigger an external library scan (--root <id> --sync --wait)
  cleanup               List library cleanup suggestions (duplicates, narrator swaps, etc.)
  matches               List pending ebook <-> audiobook match suggestions
  accept-match <id>     Accept a match suggestion
  dismiss-match <id>    Dismiss a match suggestion
  accept-all-matches    Accept all high-confidence match suggestions
  hidden                List hidden books
  reorganize            Re-run series/author normalization from book metadata
`)
}

func (a *App) cmdLibrariesList(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv libraries list")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/libraries", nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		roots, _ := res["roots"].([]any)
		rows := make([][]string, 0, len(roots))
		for _, r := range roots {
			m, _ := r.(map[string]any)
			rows = append(rows, []string{
				fmt.Sprintf("%v", m["id"]),
				fmt.Sprintf("%v", m["name"]),
				fmt.Sprintf("%v", m["kind"]),
				fmt.Sprintf("%v", m["path"]),
				fmt.Sprintf("%v", m["last_scan_status"]),
			})
		}
		return a.emitTable([]string{"ID", "NAME", "KIND", "PATH", "STATUS"}, rows)
	})
}

func (a *App) cmdLibrariesScan(ctx context.Context, args []string) error {
	fs := NewFlagSet("libraries scan")
	var rootID string
	var syncMode, wait bool
	fs.String(&rootID, "root", "", "", "Scan only a specific library root ID")
	fs.Bool(&syncMode, "sync", "", false, "Run scan synchronously in the HTTP request (watch 100s Cloudflare timeout)")
	fs.Bool(&wait, "wait", "", false, "Wait for background scan to finish via SSE + polling")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv libraries scan [--root <id>] [--sync] [--wait]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	req := map[string]any{"root_id": rootID, "sync": syncMode}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/libraries/scan", req, &res); err != nil {
		return err
	}
	if wait && !syncMode {
		final, err := c.WaitForLibraryScan(ctx, rootID)
		if err != nil {
			return err
		}
		return a.emitJSON(final)
	}
	return a.emit(res, func() error {
		fmt.Fprintln(a.Out, "Library scan started.")
		return nil
	})
}

func (a *App) cmdLibrariesSimpleGET(ctx context.Context, p string, args []string) error {
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv libraries %s\n", strings.TrimPrefix(p, "/api/libraries/"))
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, p, nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

func (a *App) cmdLibrariesMatches(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv libraries matches")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res struct {
		Matches []map[string]any `json:"matches"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/libraries/matches", nil, &res); err != nil {
		return err
	}
	if res.Matches == nil {
		res.Matches = []map[string]any{}
	}
	return a.emit(res.Matches, func() error {
		rows := make([][]string, 0, len(res.Matches))
		for _, m := range res.Matches {
			rows = append(rows, []string{
				fmt.Sprintf("%v", m["id"]),
				fmt.Sprintf("%v", m["epub_slug"]),
				fmt.Sprintf("%v", m["audio_slug"]),
				fmt.Sprintf("%v", m["score"]),
				fmt.Sprintf("%v", m["reason"]),
			})
		}
		return a.emitTable([]string{"ID", "EPUB", "AUDIO", "SCORE", "REASON"}, rows)
	})
}

func (a *App) cmdLibrariesMatchAction(ctx context.Context, args []string, action string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintf(a.Out, "Usage: vv libraries %s-match <id>\n", action)
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("usage: vv libraries %s-match <id>", action)}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	p := fmt.Sprintf("/api/libraries/matches/%s/%s", url.PathEscape(args[0]), action)
	if err := c.DoJSON(ctx, http.MethodPost, p, nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Match %s: %sed\n", args[0], action)
		return nil
	})
}

func (a *App) cmdLibrariesAcceptAllMatches(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv libraries accept-all-matches [--dry-run]")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	if a.Global.DryRun {
		var cur struct {
			Matches []map[string]any `json:"matches"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/libraries/matches", nil, &cur); err != nil {
			return err
		}
		return a.emitJSON(map[string]any{"dry_run": true, "pending_matches": len(cur.Matches), "matches": cur.Matches})
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/libraries/matches/accept-all", nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

func (a *App) cmdLibrariesReorganize(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv libraries reorganize [--dry-run]")
		return nil
	}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{
			"dry_run": true,
			"method":  http.MethodPost,
			"path":    "/api/libraries/reorganize",
			"note":    "Rebuilds normalized author and series links from book metadata",
		})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/libraries/reorganize", nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

// --- Metadata ---

func (a *App) cmdMetadata(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Out, "Usage: vv metadata (search <slug> | apply <slug> | enrich | stats)\n")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing metadata subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "search":
		fs := NewFlagSet("metadata search")
		var q, author, provider string
		fs.String(&q, "query", "q", "", "Override title/query search string")
		fs.String(&author, "author", "", "", "Override author search string")
		fs.String(&provider, "provider", "", "all", "Provider: all | audible | apple | openlibrary")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv metadata search <slug> [--query ...] [--author ...] [--provider ...]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 1 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv metadata search <slug> [flags]"}
		}
		qv := url.Values{}
		if q != "" {
			qv.Set("q", q)
		}
		if author != "" {
			qv.Set("author", author)
		}
		if provider != "" {
			qv.Set("provider", provider)
		}
		p := "/api/books/" + url.PathEscape(pos[0]) + "/metadata/search"
		if enc := qv.Encode(); enc != "" {
			p += "?" + enc
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodGet, p, nil, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	case "apply":
		fs := NewFlagSet("metadata apply")
		var jsonFile, title, subtitle, author, narrator, series, genre, isbn, description, coverURL, source string
		var seriesIndex float64
		var year int
		fs.String(&jsonFile, "json-file", "f", "", "Read full applyMetadataRequest JSON from file ('-' for stdin)")
		fs.String(&source, "source", "", "", "Metadata source label")
		fs.String(&title, "title", "", "", "Title")
		fs.String(&subtitle, "subtitle", "", "", "Subtitle")
		fs.String(&author, "author", "", "", "Author")
		fs.String(&narrator, "narrator", "", "", "Narrator")
		fs.String(&series, "series", "", "", "Series name")
		fs.Float(&seriesIndex, "series-index", "", 0, "Series number")
		fs.Int(&year, "year", "", 0, "Publication year")
		fs.String(&genre, "genre", "", "", "Genre")
		fs.String(&isbn, "isbn", "", "", "ISBN")
		fs.String(&description, "description", "", "", "Description/synopsis")
		fs.String(&coverURL, "cover-url", "", "", "Cover image URL to download and apply")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv metadata apply <slug> (--json-file <path|-> | [metadata flags])\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 1 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv metadata apply <slug> [flags]"}
		}
		req := map[string]any{}
		if jsonFile != "" {
			var raw []byte
			var err error
			if jsonFile == "-" {
				raw, err = io.ReadAll(a.In)
			} else {
				raw, err = os.ReadFile(jsonFile)
			}
			if err != nil {
				return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("read %s: %v", jsonFile, err)}
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("parse JSON: %v", err)}
			}
		} else {
			if fs.Changed("source") {
				req["source"] = source
			}
			if fs.Changed("title") {
				req["title"] = title
			}
			if fs.Changed("subtitle") {
				req["subtitle"] = subtitle
			}
			if fs.Changed("author") {
				req["author"] = author
			}
			if fs.Changed("narrator") {
				req["narrator"] = narrator
			}
			if fs.Changed("series") {
				req["series"] = series
			}
			if fs.Changed("series-index") {
				req["series_index"] = seriesIndex
			}
			if fs.Changed("year") {
				req["year"] = year
			}
			if fs.Changed("genre") {
				req["genre"] = genre
			}
			if fs.Changed("isbn") {
				req["isbn"] = isbn
			}
			if fs.Changed("description") {
				req["description"] = description
			}
			if fs.Changed("cover-url") {
				req["cover_url"] = coverURL
			}
		}
		if len(req) == 0 {
			return &CLIError{Code: ExitUsage, Message: "provide --json-file or at least one metadata flag"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/metadata/apply", req, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	case "enrich":
		fs := NewFlagSet("metadata enrich")
		var slugsCSV, seriesSlug, scope, provider, fieldsCSV string
		var overwrite, wait bool
		fs.String(&slugsCSV, "slugs", "", "", "Comma-separated book slugs")
		fs.String(&seriesSlug, "series", "", "", "Enrich books in one series slug")
		fs.String(&scope, "scope", "", "", "Scope: missing_any | missing_cover | missing_meta | all")
		fs.String(&provider, "provider", "", "auto", "Provider: auto | audible | apple | openlibrary")
		fs.Bool(&overwrite, "overwrite", "", false, "Overwrite existing non-locked fields")
		fs.String(&fieldsCSV, "fields-list", "", "", "Comma-separated metadata fields subset to enrich")
		fs.Bool(&wait, "wait", "", false, "Wait for enrichment job to finish")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv metadata enrich [flags]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		req := map[string]any{
			"scope":     scope,
			"provider":  provider,
			"overwrite": overwrite,
		}
		if slugs := parseCSV(slugsCSV); len(slugs) > 0 {
			req["slugs"] = slugs
		}
		if seriesSlug != "" {
			req["series_slug"] = seriesSlug
		}
		if fl := parseCSV(fieldsCSV); len(fl) > 0 {
			req["fields"] = fl
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var job db.JobRow
		if err := c.DoJSON(ctx, http.MethodPost, "/api/metadata/enrich", req, &job); err != nil {
			return err
		}
		return a.handleMaybeWaitJob(ctx, c, &job, wait)

	case "stats":
		if a.Global.Help {
			fmt.Fprintln(a.Out, "Usage: vv metadata stats")
			return nil
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodGet, "/api/metadata/stats", nil, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown metadata subcommand %q", sub)}
	}
}

// --- Jobs ---

func (a *App) cmdJobs(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Out, "Usage: vv jobs (list | get <id> | watch <id> | retry <id> | cancel <id> | cancel-queued | remove <id> | clear [--status ...])\n")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing jobs subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		fs := NewFlagSet("jobs list")
		var status, bookSlug string
		var limit int
		fs.String(&status, "status", "", "", "Filter by status: queued | running | done | failed | cancelled")
		fs.String(&bookSlug, "book", "", "", "Filter by book slug")
		fs.Int(&limit, "limit", "n", 50, "Maximum total jobs to fetch (1..200; default returns all active + 50 recent)")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv jobs list [--status ...] [--book <slug>] [--limit N]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		p := "/api/jobs"
		if fs.Changed("limit") && limit > 0 {
			p += "?limit=" + strconv.Itoa(limit)
		}
		var resp struct {
			Jobs []db.JobRow `json:"jobs"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, p, nil, &resp); err != nil {
			return err
		}
		out := make([]db.JobRow, 0, len(resp.Jobs))
		for _, j := range resp.Jobs {
			if status != "" && !strings.EqualFold(j.Status, status) {
				continue
			}
			if bookSlug != "" && j.BookSlug != bookSlug {
				continue
			}
			out = append(out, j)
		}
		return a.emit(out, func() error {
			rows := make([][]string, 0, len(out))
			for _, j := range out {
				rows = append(rows, []string{j.ID, j.Kind, j.BookSlug, j.Status, fmt.Sprintf("%d%%", j.ProgressPct), truncate(j.ProgressMsg, 32)})
			}
			return a.emitTable([]string{"ID", "KIND", "BOOK", "STATUS", "PCT", "MESSAGE"}, rows)
		})

	case "get":
		if a.Global.Help || len(rest) != 1 {
			fmt.Fprintln(a.Out, "Usage: vv jobs get <id>")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv jobs get <id>"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var j db.JobRow
		if err := c.DoJSON(ctx, http.MethodGet, "/api/jobs/"+url.PathEscape(rest[0]), nil, &j); err != nil {
			return err
		}
		return a.emitJob(&j)

	case "watch":
		if a.Global.Help || len(rest) != 1 {
			fmt.Fprintln(a.Out, "Usage: vv jobs watch <id>")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv jobs watch <id>"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		j, err := c.WaitForJob(ctx, rest[0])
		if j != nil {
			_ = a.emitJob(j)
		}
		return err

	case "retry":
		if a.Global.Help || len(rest) != 1 {
			fmt.Fprintln(a.Out, "Usage: vv jobs retry <id>")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv jobs retry <id>"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var j db.JobRow
		if err := c.DoJSON(ctx, http.MethodPost, "/api/jobs/"+url.PathEscape(rest[0])+"/retry", nil, &j); err != nil {
			return err
		}
		return a.emitJob(&j)

	case "cancel":
		if a.Global.Help || len(rest) != 1 {
			fmt.Fprintln(a.Out, "Usage: vv jobs cancel <id>")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv jobs cancel <id>"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodDelete, "/api/jobs/"+url.PathEscape(rest[0]), nil, &res); err != nil {
			return err
		}
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "Cancelled job %s\n", rest[0])
			return nil
		})

	case "cancel-queued":
		if a.Global.Help || len(rest) > 0 {
			fmt.Fprintln(a.Out, "Usage: vv jobs cancel-queued [--dry-run]")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv jobs cancel-queued [--dry-run]"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		if a.Global.DryRun {
			var cur struct {
				Jobs []db.JobRow `json:"jobs"`
			}
			if err := c.DoJSON(ctx, http.MethodGet, "/api/jobs", nil, &cur); err != nil {
				return err
			}
			queued := make([]db.JobRow, 0)
			for _, j := range cur.Jobs {
				if j.Status == "queued" {
					queued = append(queued, j)
				}
			}
			return a.emit(map[string]any{"dry_run": true, "would_cancel": len(queued), "jobs": queued}, func() error {
				fmt.Fprintf(a.Out, "Dry run: would cancel %d waiting job(s).\n", len(queued))
				return nil
			})
		}
		var res struct {
			OK        bool  `json:"ok"`
			Cancelled int64 `json:"cancelled"`
		}
		if err := c.DoJSON(ctx, http.MethodPost, "/api/jobs/cancel-queued", nil, &res); err != nil {
			return err
		}
		return a.emit(res, func() error {
			if res.Cancelled == 0 {
				fmt.Fprintln(a.Out, "No waiting jobs to cancel")
			} else if res.Cancelled == 1 {
				fmt.Fprintln(a.Out, "Cancelled 1 waiting job")
			} else {
				fmt.Fprintf(a.Out, "Cancelled %d waiting jobs\n", res.Cancelled)
			}
			return nil
		})

	case "remove":
		if a.Global.Help || len(rest) != 1 {
			fmt.Fprintln(a.Out, "Usage: vv jobs remove <id>")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv jobs remove <id>"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodPost, "/api/jobs/"+url.PathEscape(rest[0])+"/remove", nil, &res); err != nil {
			return err
		}
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "Removed job %s\n", rest[0])
			return nil
		})

	case "clear":
		fs := NewFlagSet("jobs clear")
		var status string
		fs.String(&status, "status", "", "", "Comma-separated statuses to clear: done, failed, cancelled (default: all finished)")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv jobs clear [--status done,failed,cancelled]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		p := "/api/jobs"
		if strings.TrimSpace(status) != "" {
			p += "?status=" + url.QueryEscape(strings.TrimSpace(status))
		}
		var res struct {
			OK      bool  `json:"ok"`
			Removed int64 `json:"removed"`
		}
		if err := c.DoJSON(ctx, http.MethodDelete, p, nil, &res); err != nil {
			return err
		}
		return a.emit(res, func() error {
			if res.Removed == 0 {
				fmt.Fprintln(a.Out, "No finished jobs to clear")
			} else if res.Removed == 1 {
				fmt.Fprintln(a.Out, "Cleared 1 job")
			} else {
				fmt.Fprintf(a.Out, "Cleared %d jobs\n", res.Removed)
			}
			return nil
		})

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown jobs subcommand %q", sub)}
	}
}

// --- Discover ---

func (a *App) cmdDiscover(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Out, "Usage: vv discover (search <query> | detail | import <gutenberg-id>)\n")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing discover subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "search":
		fs := NewFlagSet("discover search")
		var source string
		fs.String(&source, "source", "", "", "Optional source filter (e.g. gutenberg | openlibrary)")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv discover search <query> [--source ...]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) == 0 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv discover search <query>"}
		}
		qv := url.Values{"q": {strings.Join(pos, " ")}}
		if source != "" {
			qv.Set("source", source)
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodGet, "/api/discover/search?"+qv.Encode(), nil, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	case "detail":
		fs := NewFlagSet("discover detail")
		var gutenbergID, year int
		var olWorkID, title, author, isbn string
		fs.Int(&gutenbergID, "gutenberg", "", 0, "Project Gutenberg ID")
		fs.String(&olWorkID, "ol", "", "", "Open Library work ID (e.g. /works/OL123W)")
		fs.String(&title, "title", "", "", "Title hint")
		fs.String(&author, "author", "", "", "Author hint")
		fs.Int(&year, "year", "", 0, "Year hint")
		fs.String(&isbn, "isbn", "", "", "ISBN hint")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv discover detail (--gutenberg <id> | --ol <work-id>) [hints]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		qv := url.Values{}
		if gutenbergID > 0 {
			qv.Set("gutenberg_id", strconv.Itoa(gutenbergID))
		}
		if olWorkID != "" {
			qv.Set("ol_work_id", olWorkID)
		}
		if title != "" {
			qv.Set("title", title)
		}
		if author != "" {
			qv.Set("author", author)
		}
		if year > 0 {
			qv.Set("year", strconv.Itoa(year))
		}
		if isbn != "" {
			qv.Set("isbn", isbn)
		}
		if len(qv) == 0 {
			return &CLIError{Code: ExitUsage, Message: "specify --gutenberg <id> or --ol <work-id>"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodGet, "/api/discover/detail?"+qv.Encode(), nil, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	case "import":
		fs := NewFlagSet("discover import")
		var title, author, requestID string
		var wait bool
		fs.String(&title, "title", "", "", "Optional title")
		fs.String(&author, "author", "", "", "Optional author")
		fs.String(&requestID, "request-id", "", "", "Optional household request ID to fulfill")
		fs.Bool(&wait, "wait", "", false, "Wait for Gutenberg import job to finish")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv discover import <gutenberg-id> [--title ...] [--author ...] [--request-id ...] [--wait]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 1 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv discover import <gutenberg-id>"}
		}
		gid, err := strconv.Atoi(pos[0])
		if err != nil || gid <= 0 {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid gutenberg ID %q", pos[0])}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		req := map[string]any{
			"gutenberg_id": gid,
			"title":        title,
			"author":       author,
			"request_id":   requestID,
		}
		var job db.JobRow
		if err := c.DoJSON(ctx, http.MethodPost, "/api/discover/import", req, &job); err != nil {
			return err
		}
		return a.handleMaybeWaitJob(ctx, c, &job, wait)

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown discover subcommand %q", sub)}
	}
}

// --- Requests ---

func (a *App) cmdRequests(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Out, "Usage: vv requests (list | create | update <id> | delete <id>)\n")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing requests subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		if a.Global.Help {
			fmt.Fprintln(a.Out, "Usage: vv requests list")
			return nil
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var resp struct {
			Requests []map[string]any `json:"requests"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/requests", nil, &resp); err != nil {
			return err
		}
		if resp.Requests == nil {
			resp.Requests = []map[string]any{}
		}
		return a.emit(resp.Requests, func() error {
			rows := make([][]string, 0, len(resp.Requests))
			for _, r := range resp.Requests {
				rows = append(rows, []string{
					fmt.Sprintf("%v", r["id"]),
					fmt.Sprintf("%v", r["status"]),
					truncate(fmt.Sprintf("%v", r["title"]), 32),
					truncate(fmt.Sprintf("%v", r["author"]), 24),
					fmt.Sprintf("%v", r["user_id"]),
				})
			}
			return a.emitTable([]string{"ID", "STATUS", "TITLE", "AUTHOR", "USER"}, rows)
		})

	case "create":
		fs := NewFlagSet("requests create")
		var title, author, isbn, note string
		var year, gutenbergID int
		fs.String(&title, "title", "", "", "Book title (required)")
		fs.String(&author, "author", "", "", "Author")
		fs.Int(&year, "year", "", 0, "Publication year")
		fs.String(&isbn, "isbn", "", "", "ISBN")
		fs.Int(&gutenbergID, "gutenberg", "", 0, "Project Gutenberg ID")
		fs.String(&note, "note", "", "", "Optional note")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv requests create --title <title> [--author ...] [--note ...]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if strings.TrimSpace(title) == "" {
			return &CLIError{Code: ExitUsage, Message: "--title is required"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		req := map[string]any{
			"title":        title,
			"author":       author,
			"year":         year,
			"isbn":         isbn,
			"gutenberg_id": gutenbergID,
			"note":         note,
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodPost, "/api/requests", req, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	case "update":
		fs := NewFlagSet("requests update")
		var status, bookSlug string
		fs.String(&status, "status", "", "", "Status: pending | fulfilled | dismissed")
		fs.String(&bookSlug, "book-slug", "", "", "Linked book slug when fulfilling")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv requests update <id> --status <status> [--book-slug <slug>]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 1 || status == "" {
			return &CLIError{Code: ExitUsage, Message: "usage: vv requests update <id> --status <status> [--book-slug <slug>]"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodPatch, "/api/requests/"+url.PathEscape(pos[0]), map[string]string{"status": status, "book_slug": bookSlug}, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	case "delete":
		if a.Global.Help || len(rest) != 1 {
			fmt.Fprintln(a.Out, "Usage: vv requests delete <id>")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv requests delete <id>"}
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodDelete, "/api/requests/"+url.PathEscape(rest[0]), nil, &res); err != nil {
			return err
		}
		return a.emitJSON(res)

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown requests subcommand %q", sub)}
	}
}

// --- Users ---

func (a *App) cmdUsers(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Out, "Usage: vv users (list | upsert <email> | delete <email>)\n")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing users subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		if a.Global.Help {
			fmt.Fprintln(a.Out, "Usage: vv users list")
			return nil
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var resp struct {
			Users []db.UserRow `json:"users"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/users", nil, &resp); err != nil {
			return err
		}
		if resp.Users == nil {
			resp.Users = []db.UserRow{}
		}
		return a.emit(resp.Users, func() error {
			rows := make([][]string, 0, len(resp.Users))
			for _, u := range resp.Users {
				tags := "all"
				if len(u.AllowedTags) > 0 {
					tags = strings.Join(u.AllowedTags, ",")
				}
				rows = append(rows, []string{u.ID, u.DisplayName, u.Role, tags, fmt.Sprintf("%v", u.CanDiscover)})
			}
			return a.emitTable([]string{"ID", "NAME", "ROLE", "SHELF TAGS", "DISCOVER"}, rows)
		})

	case "upsert":
		fs := NewFlagSet("users upsert")
		var name, role, tagsCSV, canDiscoverStr string
		fs.String(&name, "name", "", "", "Display name")
		fs.String(&role, "role", "", "", "Role: admin | reader")
		fs.String(&tagsCSV, "tags", "", "", "Allowed shelf tags (comma-separated; empty string clears to all shelves)")
		fs.String(&canDiscoverStr, "can-discover", "", "", "Book discovery override: true | false | default")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv users upsert <email> [--name ...] [--role admin|reader] [--tags ...] [--can-discover true|false|default] [--dry-run]\n\nPreserves omitted fields for existing users so partial updates never clear shelf tags.\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
			return &CLIError{Code: ExitUsage, Message: "usage: vv users upsert <email> [flags]"}
		}
		targetID := strings.ToLower(strings.TrimSpace(pos[0]))
		c, _, err := a.client()
		if err != nil {
			return err
		}
		// Fetch existing user first so omitted flags NEVER silently wipe allowed_tags, role, or display_name.
		var curResp struct {
			Users []db.UserRow `json:"users"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/users", nil, &curResp); err != nil {
			return err
		}
		var existing *db.UserRow
		for i := range curResp.Users {
			if strings.EqualFold(curResp.Users[i].ID, targetID) {
				existing = &curResp.Users[i]
				break
			}
		}

		finalName := ""
		finalRole := "reader"
		finalTags := []string{}
		if existing != nil {
			finalName = existing.DisplayName
			finalRole = existing.Role
			if existing.AllowedTags != nil {
				finalTags = append([]string(nil), existing.AllowedTags...)
			}
		}
		if fs.Changed("name") {
			finalName = name
		}
		if fs.Changed("role") {
			finalRole = strings.ToLower(strings.TrimSpace(role))
		}
		if fs.Changed("tags") {
			parsed := parseCSV(tagsCSV)
			if parsed == nil {
				parsed = []string{}
			}
			finalTags = parsed
		}

		req := map[string]any{
			"id":           targetID,
			"display_name": finalName,
			"role":         finalRole,
			"allowed_tags": finalTags,
		}
		if fs.Changed("can-discover") {
			switch strings.ToLower(strings.TrimSpace(canDiscoverStr)) {
			case "true":
				req["can_discover"] = true
			case "false":
				req["can_discover"] = false
			case "default", "null", "":
				req["can_discover"] = nil
			default:
				return &CLIError{Code: ExitUsage, Message: "--can-discover must be true, false, or default"}
			}
		}

		if a.Global.DryRun {
			return a.emitJSON(map[string]any{"dry_run": true, "existing": existing != nil, "payload": req})
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodPost, "/api/users", req, &res); err != nil {
			return err
		}
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "Saved user %s (%s)\n", targetID, finalRole)
			return nil
		})

	case "delete":
		if a.Global.Help || len(rest) != 1 {
			fmt.Fprintln(a.Out, "Usage: vv users delete <email> [--dry-run]")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv users delete <email>"}
		}
		id := strings.TrimSpace(rest[0])
		if a.Global.DryRun {
			return a.emitJSON(map[string]any{"dry_run": true, "method": http.MethodDelete, "path": "/api/users/" + id})
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodDelete, "/api/users/"+url.PathEscape(id), nil, &res); err != nil {
			return err
		}
		return a.emit(res, func() error {
			fmt.Fprintf(a.Out, "Deleted user %s\n", id)
			return nil
		})

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown users subcommand %q", sub)}
	}
}
