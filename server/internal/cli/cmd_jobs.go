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
			Jobs []model.JobRow `json:"jobs"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, p, nil, &resp); err != nil {
			return err
		}
		out := make([]model.JobRow, 0, len(resp.Jobs))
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
		var j model.JobRow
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
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPost, "/api/jobs/"+url.PathEscape(rest[0])+"/retry", nil)
		}
		c, _, err := a.client()
		if err != nil {
			return err
		}
		var j model.JobRow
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
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodDelete, "/api/jobs/"+url.PathEscape(rest[0]), nil)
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
				Jobs []model.JobRow `json:"jobs"`
			}
			if err := c.DoJSON(ctx, http.MethodGet, "/api/jobs", nil, &cur); err != nil {
				return err
			}
			queued := make([]model.JobRow, 0)
			for _, j := range cur.Jobs {
				if j.Status == model.JobStatusQueued {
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
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodPost, "/api/jobs/"+url.PathEscape(rest[0])+"/remove", nil)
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
		p := "/api/jobs"
		if strings.TrimSpace(status) != "" {
			p += "?status=" + url.QueryEscape(strings.TrimSpace(status))
		}
		if a.Global.DryRun {
			return a.emitDryRun(http.MethodDelete, p, nil)
		}
		c, _, err := a.client()
		if err != nil {
			return err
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
