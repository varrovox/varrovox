package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
)

func (a *App) cmdUsers(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Out, "Usage: vv users (list | upsert <user-id> | delete <user-id>)\n")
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
			Users []model.UserRow `json:"users"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/users", nil, &resp); err != nil {
			return err
		}
		if resp.Users == nil {
			resp.Users = []model.UserRow{}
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
			fmt.Fprintf(a.Out, "Usage: vv users upsert <user-id> [--name ...] [--role admin|reader] [--tags ...] [--can-discover true|false|default] [--dry-run]\n\nPreserves omitted fields for existing users so partial updates never clear shelf tags.\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pos := fs.Args()
		if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
			return &CLIError{Code: ExitUsage, Message: "usage: vv users upsert <user-id> [flags]"}
		}
		targetID := strings.ToLower(strings.TrimSpace(pos[0]))
		c, _, err := a.client()
		if err != nil {
			return err
		}
		// Fetch existing user first so omitted flags NEVER silently wipe allowed_tags, role, or display_name.
		var curResp struct {
			Users []model.UserRow `json:"users"`
		}
		if err := c.DoJSON(ctx, http.MethodGet, "/api/users", nil, &curResp); err != nil {
			return err
		}
		var existing *model.UserRow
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
			fmt.Fprintln(a.Out, "Usage: vv users delete <user-id> [--dry-run]")
			if a.Global.Help {
				return nil
			}
			return &CLIError{Code: ExitUsage, Message: "usage: vv users delete <user-id>"}
		}
		id := strings.TrimSpace(rest[0])
		if a.Global.DryRun {
			return a.emitJSON(map[string]any{"dry_run": true, "method": http.MethodDelete, "path": "/api/users/" + url.PathEscape(id)})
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
