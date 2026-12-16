package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
)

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
		req := map[string]any{
			"gutenberg_id": gid,
			"title":        title,
			"author":       author,
			"request_id":   requestID,
		}
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPost, "/api/discover/import", req)
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var job model.JobRow
		if err := c.DoJSON(ctx, http.MethodPost, "/api/discover/import", req, &job); err != nil {
			return err
		}
		return a.handleMaybeWaitJob(ctx, c, &job, wait)

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown discover subcommand %q", sub)}
	}
}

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
		req := map[string]any{
			"title":        title,
			"author":       author,
			"year":         year,
			"isbn":         isbn,
			"gutenberg_id": gutenbergID,
			"note":         note,
		}
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPost, "/api/requests", req)
		}
		c, _, err := a.client()
		if err != nil {
			return err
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
		req := map[string]string{"status": status, "book_slug": bookSlug}
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPatch, "/api/requests/"+url.PathEscape(pos[0]), req)
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var res map[string]any
		if err := c.DoJSON(ctx, http.MethodPatch, "/api/requests/"+url.PathEscape(pos[0]), req, &res); err != nil {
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
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodDelete, "/api/requests/"+url.PathEscape(rest[0]), nil)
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
