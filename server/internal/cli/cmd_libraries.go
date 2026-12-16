package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
)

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
	var raw map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/libraries", nil, &raw); err != nil {
		return err
	}
	var res struct {
		Roots []model.LibraryRootRow `json:"roots"`
	}
	if b, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(b, &res)
	}
	return a.emit(raw, func() error {
		rows := make([][]string, 0, len(res.Roots))
		for _, r := range res.Roots {
			rows = append(rows, []string{r.ID, r.Name, r.Kind, r.Path, r.Status})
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
	req := map[string]any{"root_id": rootID, "sync": syncMode}
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, "/api/libraries/scan", req)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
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
		Matches []model.MatchSuggestionRow `json:"matches"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/libraries/matches", nil, &res); err != nil {
		return err
	}
	if res.Matches == nil {
		res.Matches = []model.MatchSuggestionRow{}
	}
	return a.emit(res.Matches, func() error {
		rows := make([][]string, 0, len(res.Matches))
		for _, m := range res.Matches {
			rows = append(rows, []string{m.ID, m.EPUBSlug, m.AudioSlug, fmt.Sprintf("%.2f", m.Score), m.Reason})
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
	p := fmt.Sprintf("/api/libraries/matches/%s/%s", url.PathEscape(args[0]), action)
	if a.Global.DryRun {
		return a.emitDryRun(http.MethodPost, p, nil)
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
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
