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
	"github.com/varrovox/varrovox/server/internal/discover"
)

// --- Series ---

func (a *App) cmdSeries(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printSeriesHelp()
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing series subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdSeriesList(ctx, rest)
	case "get":
		return a.cmdSeriesGet(ctx, rest)
	case "create":
		return a.cmdSeriesCreate(ctx, rest, false)
	case "ensure":
		return a.cmdSeriesCreate(ctx, rest, true)
	case "update":
		return a.cmdSeriesUpdate(ctx, rest)
	case "delete":
		return a.cmdSeriesDelete(ctx, rest)
	case "merge":
		return a.cmdSeriesMerge(ctx, rest)
	case "set-books":
		return a.cmdSeriesSetBooks(ctx, rest)
	case "sync-order":
		return a.cmdSeriesSyncOrder(ctx, rest)
	case "tag":
		return a.cmdSeriesTag(ctx, rest)
	default:
		if a.Global.Help {
			a.printSeriesHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown series subcommand %q", sub)}
	}
}

func (a *App) printSeriesHelp() {
	fmt.Fprint(a.Out, `Usage: vv series <subcommand> [flags] [args]

Subcommands:
  list                       List all series
  get <slug>                 Show series details and ordered books
  create <name>              Create a new series
  ensure <name>              Return existing series by name/slug, or create it
  update <slug>              Update series name or description
  delete <slug>              Delete a series (books are kept)
  merge <from> --into <to>   Merge source series <from> into target series <to>
  set-books <slug> ...       Set ordered book sequence in a series
  sync-order <slug>          Look up online reading order (preview unless --apply)
  tag <slug>                 Bulk add/remove shelf tags on all books in a series
`)
}

func (a *App) cmdSeriesList(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv series list")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var resp struct {
		Series []map[string]any `json:"series"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/series", nil, &resp); err != nil {
		return err
	}
	if resp.Series == nil {
		resp.Series = []map[string]any{}
	}
	return a.emit(resp.Series, func() error {
		rows := make([][]string, 0, len(resp.Series))
		for _, s := range resp.Series {
			slug, _ := s["slug"].(string)
			name, _ := s["name"].(string)
			count, _ := s["book_count"].(float64)
			authors, _ := s["authors"].([]any)
			var authStrs []string
			for _, x := range authors {
				if str, ok := x.(string); ok {
					authStrs = append(authStrs, str)
				}
			}
			rows = append(rows, []string{slug, truncate(name, 34), fmt.Sprintf("%d", int(count)), truncate(strings.Join(authStrs, ", "), 30)})
		}
		return a.emitTable([]string{"SLUG", "NAME", "BOOKS", "AUTHORS"}, rows)
	})
}

func (a *App) cmdSeriesGet(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv series get <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv series get <slug>"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/series/"+url.PathEscape(args[0]), nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

func (a *App) cmdSeriesCreate(ctx context.Context, args []string, ensure bool) error {
	verb := "create"
	if ensure {
		verb = "ensure"
	}
	fs := NewFlagSet("series " + verb)
	var desc string
	fs.String(&desc, "description", "", "", "Optional series description")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv series %s <name> [--description <text>]\n\nFlags:\n%s", verb, fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("usage: vv series %s <name>", verb)}
	}
	name := strings.TrimSpace(pos[0])
	c, _, err := a.client()
	if err != nil {
		return err
	}
	if ensure {
		var listResp struct {
			Series []map[string]any `json:"series"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/series", nil, &listResp); err != nil {
			return err
		}
		for _, s := range listResp.Series {
			sName, _ := s["name"].(string)
			sSlug, _ := s["slug"].(string)
			if strings.EqualFold(strings.TrimSpace(sName), name) || strings.EqualFold(strings.TrimSpace(sSlug), name) {
				s["created"] = false
				return a.emit(s, func() error {
					fmt.Fprintf(a.Out, "Existing series: %s (%s)\n", sName, sSlug)
					return nil
				})
			}
		}
	}
	req := map[string]string{"name": name, "description": desc}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "action": "create_series", "payload": req})
	}
	var row map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/series", req, &row); err != nil {
		return err
	}
	if ensure {
		row["created"] = true
	}
	return a.emit(row, func() error {
		fmt.Fprintf(a.Out, "Created series: %v (%v)\n", row["name"], row["slug"])
		return nil
	})
}

func (a *App) cmdSeriesUpdate(ctx context.Context, args []string) error {
	fs := NewFlagSet("series update")
	var name, desc string
	fs.String(&name, "name", "", "", "New series name")
	fs.String(&desc, "description", "", "", "New series description")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv series update <slug> [--name <name>] [--description <text>]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv series update <slug> [--name ...] [--description ...]"}
	}
	req := map[string]any{}
	if fs.Changed("name") {
		req["name"] = name
	}
	if fs.Changed("description") {
		req["description"] = desc
	}
	if len(req) == 0 {
		return &CLIError{Code: ExitUsage, Message: "specify at least one of --name or --description"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPatch, "/api/series/"+url.PathEscape(pos[0]), req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated series %s\n", pos[0])
		return nil
	})
}

func (a *App) cmdSeriesDelete(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv series delete <slug> [--dry-run]")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv series delete <slug>"}
	}
	slug := args[0]
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "method": http.MethodDelete, "path": "/api/series/" + slug})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodDelete, "/api/series/"+url.PathEscape(slug), nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Deleted series %s\n", slug)
		return nil
	})
}

func (a *App) cmdSeriesMerge(ctx context.Context, args []string) error {
	fs := NewFlagSet("series merge")
	var into string
	fs.String(&into, "into", "", "", "Target series slug to keep (required)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv series merge <from-slug> --into <to-slug> [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 || strings.TrimSpace(into) == "" {
		return &CLIError{Code: ExitUsage, Message: "usage: vv series merge <from-slug> --into <to-slug>"}
	}
	fromSlug := strings.TrimSpace(pos[0])
	toSlug := strings.TrimSpace(into)
	// Server puts the kept target slug in the URL and source_slug in the body.
	req := map[string]string{"source_slug": fromSlug}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{
			"dry_run":     true,
			"target_slug": toSlug,
			"source_slug": fromSlug,
			"effect":      fmt.Sprintf("merge books from %q into %q and delete %q", fromSlug, toSlug, fromSlug),
		})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/series/"+url.PathEscape(toSlug)+"/merge", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Merged series %s into %s\n", fromSlug, toSlug)
		return nil
	})
}

func (a *App) cmdSeriesSetBooks(ctx context.Context, args []string) error {
	fs := NewFlagSet("series set-books")
	var filePath string
	var replaceAll bool
	fs.String(&filePath, "file", "f", "", "Read JSON array of {book_slug, sequence, sequence_label?, year?} from file ('-' for stdin)")
	fs.Bool(&replaceAll, "replace-all", "", false, "Remove books not in this list from the series")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv series set-books <series-slug> (<book[:seq]>... | --file <path|->) [--replace-all] [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) < 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv series set-books <series-slug> (<book[:seq]>... | --file <path|->)"}
	}
	slug := pos[0]
	var entries []db.SeriesBookOrderEntry
	if filePath != "" {
		var raw []byte
		var err error
		if filePath == "-" {
			raw, err = io.ReadAll(a.In)
		} else {
			raw, err = os.ReadFile(filePath)
		}
		if err != nil {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("read %s: %v", filePath, err)}
		}
		if err := json.Unmarshal(raw, &entries); err != nil {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("parse JSON book list: %v", err)}
		}
	} else {
		specs := pos[1:]
		if len(specs) == 0 {
			return &CLIError{Code: ExitUsage, Message: "provide at least one <book[:seq]> argument or --file"}
		}
		for i, sp := range specs {
			bSlug := sp
			seq := float64(i + 1)
			if k, v, ok := strings.Cut(sp, ":"); ok {
				bSlug = strings.TrimSpace(k)
				n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil {
					return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid sequence number in %q", sp)}
				}
				seq = n
			}
			entries = append(entries, db.SeriesBookOrderEntry{BookSlug: bSlug, Sequence: seq})
		}
	}
	req := map[string]any{"books": entries, "replace_all": replaceAll}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "series_slug": slug, "payload": req})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPut, "/api/series/"+url.PathEscape(slug)+"/books", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated %d book(s) in series %s\n", len(entries), slug)
		return nil
	})
}

func (a *App) cmdSeriesSyncOrder(ctx context.Context, args []string) error {
	fs := NewFlagSet("series sync-order")
	var apply bool
	fs.Bool(&apply, "apply", "", false, "Apply matched sequence numbers and years via PUT /api/series/{slug}/books")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv series sync-order <slug> [--apply]\n\nNote: preview-only unless --apply is passed.\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv series sync-order <slug> [--apply]"}
	}
	slug := pos[0]
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var preview discover.SeriesOrderPreview
	if err := c.DoJSON(ctx, http.MethodPost, "/api/series/"+url.PathEscape(slug)+"/sync-order", nil, &preview); err != nil {
		return err
	}
	if !apply {
		return a.emit(preview, func() error {
			rows := make([][]string, 0, len(preview.Items))
			for _, it := range preview.Items {
				rows = append(rows, []string{
					it.BookSlug,
					fmt.Sprintf("%g -> %g", it.CurrentSequence, it.SuggestedSequence),
					it.Status,
					it.Source,
				})
			}
			return a.emitTable([]string{"BOOK", "SEQUENCE", "STATUS", "SOURCE"}, rows)
		})
	}
	var updates []db.SeriesBookOrderEntry
	for _, it := range preview.Items {
		if it.Status != "matched" && it.Status != "year_only" {
			continue
		}
		seq := it.CurrentSequence
		if it.Status == "matched" && it.SuggestedSequence > 0 {
			seq = it.SuggestedSequence
		}
		entry := db.SeriesBookOrderEntry{BookSlug: it.BookSlug, Sequence: seq}
		if it.SuggestedYear > 0 {
			y := it.SuggestedYear
			entry.Year = &y
		}
		updates = append(updates, entry)
	}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "preview": preview, "would_apply": updates})
	}
	if len(updates) > 0 {
		req := map[string]any{"books": updates, "replace_all": false}
		if err := c.DoJSON(ctx, http.MethodPut, "/api/series/"+url.PathEscape(slug)+"/books", req, nil); err != nil {
			return err
		}
	}
	out := map[string]any{"ok": true, "applied": len(updates), "preview": preview}
	return a.emit(out, func() error {
		fmt.Fprintf(a.Out, "Applied reading order updates to %d book(s) in %s\n", len(updates), slug)
		return nil
	})
}

func (a *App) cmdSeriesTag(ctx context.Context, args []string) error {
	return a.cmdBulkTagEntity(ctx, "series", args)
}

func (a *App) cmdBulkTagEntity(ctx context.Context, entity string, args []string) error {
	fs := NewFlagSet(entity + " tag")
	var addTags, removeTags []string
	fs.StringSlice(&addTags, "add", "", "Tag to add (repeatable or comma-separated)")
	fs.StringSlice(&removeTags, "remove", "", "Tag to remove (repeatable or comma-separated)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv %s tag <slug> [--add <tag>] [--remove <tag>]\n\nFlags:\n%s", entity, fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("usage: vv %s tag <slug> [--add ...] [--remove ...]", entity)}
	}
	var addFlat, rmFlat []string
	for _, x := range addTags {
		addFlat = append(addFlat, parseCSV(x)...)
	}
	for _, x := range removeTags {
		rmFlat = append(rmFlat, parseCSV(x)...)
	}
	if len(addFlat) == 0 && len(rmFlat) == 0 {
		return &CLIError{Code: ExitUsage, Message: "specify at least one --add or --remove tag"}
	}
	req := map[string][]string{"add_tags": addFlat, "remove_tags": rmFlat}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/"+entity+"/"+url.PathEscape(pos[0])+"/tags", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated tags for %s %s\n", entity, pos[0])
		return nil
	})
}

// --- Collections ---

func (a *App) cmdCollections(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printCollectionsHelp()
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing collections subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdCollectionsList(ctx, rest)
	case "get":
		return a.cmdCollectionsGet(ctx, rest)
	case "create":
		return a.cmdCollectionsCreate(ctx, rest)
	case "update":
		return a.cmdCollectionsUpdate(ctx, rest)
	case "delete":
		return a.cmdCollectionsDelete(ctx, rest)
	case "add":
		return a.cmdCollectionsModifyItems(ctx, rest, http.MethodPost)
	case "remove":
		return a.cmdCollectionsModifyItems(ctx, rest, http.MethodDelete)
	case "tag":
		return a.cmdBulkTagEntity(ctx, "collections", rest)
	default:
		if a.Global.Help {
			a.printCollectionsHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown collections subcommand %q", sub)}
	}
}

func (a *App) printCollectionsHelp() {
	fmt.Fprint(a.Out, `Usage: vv collections <subcommand> [flags] [args]

Subcommands:
  list           List collections
  get <slug>     Show collection details and members
  create <name>  Create a collection
  update <slug>  Update collection metadata
  delete <slug>  Delete a collection
  add <slug>     Add books and/or series to a collection
  remove <slug>  Remove books and/or series from a collection
  tag <slug>     Bulk add/remove shelf tags across a collection
`)
}

func (a *App) cmdCollectionsList(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv collections list")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var resp struct {
		Collections []map[string]any `json:"collections"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/collections", nil, &resp); err != nil {
		return err
	}
	if resp.Collections == nil {
		resp.Collections = []map[string]any{}
	}
	return a.emit(resp.Collections, func() error {
		rows := make([][]string, 0, len(resp.Collections))
		for _, col := range resp.Collections {
			slug, _ := col["slug"].(string)
			name, _ := col["name"].(string)
			kind, _ := col["kind"].(string)
			count, _ := col["book_count"].(float64)
			shared, _ := col["is_shared"].(bool)
			vis := "private"
			if shared {
				vis = "shared"
			}
			rows = append(rows, []string{slug, truncate(name, 34), kind, vis, fmt.Sprintf("%d", int(count))})
		}
		return a.emitTable([]string{"SLUG", "NAME", "KIND", "SCOPE", "BOOKS"}, rows)
	})
}

func (a *App) cmdCollectionsGet(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv collections get <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv collections get <slug>"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/collections/"+url.PathEscape(args[0]), nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

func (a *App) cmdCollectionsCreate(ctx context.Context, args []string) error {
	fs := NewFlagSet("collections create")
	var desc, kind string
	var privateFlag, sharedFlag, collapse bool
	var books, series []string
	fs.String(&desc, "description", "", "", "Collection description")
	fs.String(&kind, "kind", "", "manual", "Collection kind (manual | universe | catalog | playlist)")
	fs.Bool(&privateFlag, "private", "", false, "Create as private personal collection")
	fs.Bool(&sharedFlag, "shared", "", true, "Whether collection is shared (admin default true)")
	fs.Bool(&collapse, "collapse", "", false, "Collapse books into this collection on the main shelf")
	fs.StringSlice(&books, "book", "", "Initial book slug to include (repeatable)")
	fs.StringSlice(&series, "series", "", "Initial series slug to include (repeatable)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv collections create <name> [flags]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv collections create <name> [flags]"}
	}
	req := map[string]any{
		"name":              strings.TrimSpace(pos[0]),
		"description":       desc,
		"kind":              kind,
		"collapse_on_shelf": collapse,
		"book_slugs":        books,
		"series_slugs":      series,
	}
	if privateFlag {
		req["shared"] = false
	} else if fs.Changed("shared") {
		req["shared"] = sharedFlag
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/collections", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Created collection: %v (%v)\n", res["name"], res["slug"])
		return nil
	})
}

func (a *App) cmdCollectionsUpdate(ctx context.Context, args []string) error {
	fs := NewFlagSet("collections update")
	var name, desc, kind string
	var shared, collapse bool
	fs.String(&name, "name", "", "", "New collection name")
	fs.String(&desc, "description", "", "", "New description")
	fs.String(&kind, "kind", "", "", "New kind")
	fs.Bool(&shared, "shared", "", false, "Set shared visibility (--shared=true|false)")
	fs.Bool(&collapse, "collapse", "", false, "Set collapse_on_shelf (--collapse=true|false)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv collections update <slug> [flags]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv collections update <slug> [flags]"}
	}
	req := map[string]any{}
	if fs.Changed("name") {
		req["name"] = name
	}
	if fs.Changed("description") {
		req["description"] = desc
	}
	if fs.Changed("kind") {
		req["kind"] = kind
	}
	if fs.Changed("shared") {
		req["shared"] = shared
	}
	if fs.Changed("collapse") {
		req["collapse_on_shelf"] = collapse
	}
	if len(req) == 0 {
		return &CLIError{Code: ExitUsage, Message: "specify at least one field to update"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPatch, "/api/collections/"+url.PathEscape(pos[0]), req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated collection %s\n", pos[0])
		return nil
	})
}

func (a *App) cmdCollectionsDelete(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv collections delete <slug> [--dry-run]")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv collections delete <slug>"}
	}
	slug := args[0]
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{"dry_run": true, "method": http.MethodDelete, "path": "/api/collections/" + slug})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodDelete, "/api/collections/"+url.PathEscape(slug), nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Deleted collection %s\n", slug)
		return nil
	})
}

func (a *App) cmdCollectionsModifyItems(ctx context.Context, args []string, method string) error {
	verb := "add"
	if method == http.MethodDelete {
		verb = "remove"
	}
	fs := NewFlagSet("collections " + verb)
	var books, series []string
	fs.StringSlice(&books, "book", "", "Book slug (repeatable or comma-separated)")
	fs.StringSlice(&series, "series", "", "Series slug (repeatable or comma-separated)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv collections %s <slug> [--book <slug>] [--series <slug>]\n\nFlags:\n%s", verb, fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("usage: vv collections %s <slug> [--book ...] [--series ...]", verb)}
	}
	var bFlat, sFlat []string
	for _, x := range books {
		bFlat = append(bFlat, parseCSV(x)...)
	}
	for _, x := range series {
		sFlat = append(sFlat, parseCSV(x)...)
	}
	if len(bFlat) == 0 && len(sFlat) == 0 {
		return &CLIError{Code: ExitUsage, Message: "specify at least one --book or --series"}
	}
	req := map[string][]string{"books": bFlat, "series": sFlat}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, method, "/api/collections/"+url.PathEscape(pos[0])+"/items", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated items in collection %s\n", pos[0])
		return nil
	})
}

// --- Authors ---

func (a *App) cmdAuthors(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printAuthorsHelp()
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "missing authors subcommand"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdAuthorsList(ctx, rest)
	case "get":
		return a.cmdAuthorsGet(ctx, rest)
	case "update":
		return a.cmdAuthorsUpdate(ctx, rest)
	case "merge":
		return a.cmdAuthorsMerge(ctx, rest)
	case "swap-narrator":
		return a.cmdAuthorsSwapNarrator(ctx, rest)
	default:
		if a.Global.Help {
			a.printAuthorsHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown authors subcommand %q", sub)}
	}
}

func (a *App) printAuthorsHelp() {
	fmt.Fprint(a.Out, `Usage: vv authors <subcommand> [flags] [args]

Subcommands:
  list                        List all normalized authors
  get <slug>                  Show author details and books
  update <slug>               Rename an author or edit bio (--name, --bio)
  merge <from> --into <to>    Merge duplicate author <from> into <to>
  swap-narrator <slug>        Move a miscredited author into narrator (--replacement-author)
`)
}

func (a *App) cmdAuthorsList(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv authors list")
		return nil
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var resp struct {
		Authors []map[string]any `json:"authors"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/authors", nil, &resp); err != nil {
		return err
	}
	if resp.Authors == nil {
		resp.Authors = []map[string]any{}
	}
	return a.emit(resp.Authors, func() error {
		rows := make([][]string, 0, len(resp.Authors))
		for _, au := range resp.Authors {
			slug, _ := au["slug"].(string)
			name, _ := au["name"].(string)
			bc, _ := au["book_count"].(float64)
			sc, _ := au["series_count"].(float64)
			rows = append(rows, []string{slug, truncate(name, 34), fmt.Sprintf("%d", int(bc)), fmt.Sprintf("%d", int(sc))})
		}
		return a.emitTable([]string{"SLUG", "NAME", "BOOKS", "SERIES"}, rows)
	})
}

func (a *App) cmdAuthorsGet(ctx context.Context, args []string) error {
	if a.Global.Help || len(args) != 1 {
		fmt.Fprintln(a.Out, "Usage: vv authors get <slug>")
		if a.Global.Help {
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: "usage: vv authors get <slug>"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/authors/"+url.PathEscape(args[0]), nil, &res); err != nil {
		return err
	}
	return a.emitJSON(res)
}

func (a *App) cmdAuthorsUpdate(ctx context.Context, args []string) error {
	fs := NewFlagSet("authors update")
	var name, bio string
	fs.String(&name, "name", "", "", "New canonical author name")
	fs.String(&bio, "bio", "", "", "Author biography")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv authors update <slug> [--name <name>] [--bio <text>]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv authors update <slug> [--name ...] [--bio ...]"}
	}
	req := map[string]any{}
	if fs.Changed("name") {
		req["name"] = name
	}
	if fs.Changed("bio") {
		req["bio"] = bio
	}
	if len(req) == 0 {
		return &CLIError{Code: ExitUsage, Message: "specify at least one of --name or --bio"}
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPatch, "/api/authors/"+url.PathEscape(pos[0]), req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Updated author %s\n", pos[0])
		return nil
	})
}

func (a *App) cmdAuthorsMerge(ctx context.Context, args []string) error {
	fs := NewFlagSet("authors merge")
	var into string
	fs.String(&into, "into", "", "", "Target canonical author slug to keep (required)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv authors merge <from-slug> --into <to-slug> [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 || strings.TrimSpace(into) == "" {
		return &CLIError{Code: ExitUsage, Message: "usage: vv authors merge <from-slug> --into <to-slug>"}
	}
	fromSlug := strings.TrimSpace(pos[0])
	toSlug := strings.TrimSpace(into)
	req := map[string]string{"source_slug": fromSlug}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{
			"dry_run":     true,
			"target_slug": toSlug,
			"source_slug": fromSlug,
			"effect":      fmt.Sprintf("merge author %q into %q and delete %q", fromSlug, toSlug, fromSlug),
		})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/authors/"+url.PathEscape(toSlug)+"/merge", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Merged author %s into %s\n", fromSlug, toSlug)
		return nil
	})
}

func (a *App) cmdAuthorsSwapNarrator(ctx context.Context, args []string) error {
	fs := NewFlagSet("authors swap-narrator")
	var replacement string
	fs.String(&replacement, "replacement-author", "", "", "Replacement canonical author name (required)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv authors swap-narrator <author-slug> --replacement-author <name> [--dry-run]\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 1 || strings.TrimSpace(replacement) == "" {
		return &CLIError{Code: ExitUsage, Message: "usage: vv authors swap-narrator <author-slug> --replacement-author <name>"}
	}
	slug := strings.TrimSpace(pos[0])
	req := map[string]string{"replacement_author": strings.TrimSpace(replacement)}
	if a.Global.DryRun {
		return a.emitJSON(map[string]any{
			"dry_run":            true,
			"author_slug":        slug,
			"replacement_author": req["replacement_author"],
		})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodPost, "/api/authors/"+url.PathEscape(slug)+"/swap-narrator", req, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		fmt.Fprintf(a.Out, "Moved %s to narrator (replacement author: %s)\n", slug, req["replacement_author"])
		return nil
	})
}
