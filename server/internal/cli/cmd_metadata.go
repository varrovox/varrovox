package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"

	"github.com/varrovox/varrovox/server/internal/model"
)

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
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPost, "/api/books/"+url.PathEscape(pos[0])+"/metadata/apply", req)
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
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPost, "/api/metadata/enrich", req)
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var job model.JobRow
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
