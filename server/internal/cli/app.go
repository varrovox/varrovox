package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/db"
)

type App struct {
	In         io.Reader
	Out        io.Writer
	Err        io.Writer
	IsTTY      bool
	ConfigPath string
	HTTPClient *http.Client // optional custom transport (used in tests)
	Getenv     func(string) string
	Global     GlobalOpts
}

func (a *App) getenv(k string) string {
	if a.Getenv != nil {
		return a.Getenv(k)
	}
	return os.Getenv(k)
}

func (a *App) resolveConfig() (ResolvedConfig, error) {
	return ResolveConfig(a.ConfigPath, a.Global, a.getenv)
}

func (a *App) client() (*Client, ResolvedConfig, error) {
	cfg, err := a.resolveConfig()
	if err != nil {
		return nil, cfg, err
	}
	c, err := NewClient(cfg, a.HTTPClient, a.Err, a.Global.Quiet)
	return c, cfg, err
}

func (a *App) Run(ctx context.Context, argv []string) int {
	if a.In == nil {
		a.In = os.Stdin
	}
	if a.Out == nil {
		a.Out = os.Stdout
	}
	if a.Err == nil {
		a.Err = os.Stderr
	}
	g, rest, err := extractGlobalFlags(argv)
	if err != nil {
		a.Global = g
		a.printError(err)
		return ExitCodeForError(err)
	}
	a.Global = g

	if len(rest) == 0 {
		a.printRootHelp()
		if g.Help {
			return ExitOK
		}
		return ExitUsage
	}
	if rest[0] == "help" {
		if len(rest) == 1 {
			a.printRootHelp()
			return ExitOK
		}
		a.Global.Help = true
		rest = rest[1:]
	}

	if err := a.dispatch(ctx, rest); err != nil {
		a.printError(err)
		return ExitCodeForError(err)
	}
	return ExitOK
}

func (a *App) dispatch(ctx context.Context, args []string) error {
	cmd := args[0]
	sub := args[1:]
	switch cmd {
	case "health":
		return a.cmdHealth(ctx, sub)
	case "whoami":
		return a.cmdWhoami(ctx, sub)
	case "config":
		return a.cmdConfig(sub)
	case "books":
		return a.cmdBooks(ctx, sub)
	case "series":
		return a.cmdSeries(ctx, sub)
	case "collections":
		return a.cmdCollections(ctx, sub)
	case "authors":
		return a.cmdAuthors(ctx, sub)
	case "audio":
		return a.cmdAudio(ctx, sub)
	case "lexicon":
		return a.cmdLexicon(ctx, sub)
	case "script":
		return a.cmdScript(ctx, sub)
	case "libraries":
		return a.cmdLibraries(ctx, sub)
	case "metadata":
		return a.cmdMetadata(ctx, sub)
	case "jobs":
		return a.cmdJobs(ctx, sub)
	case "discover":
		return a.cmdDiscover(ctx, sub)
	case "requests":
		return a.cmdRequests(ctx, sub)
	case "users":
		return a.cmdUsers(ctx, sub)
	case "api":
		return a.cmdAPI(ctx, sub)
	default:
		if a.Global.Help {
			a.printRootHelp()
			return nil
		}
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown command %q (run 'vv --help')", cmd)}
	}
}

func (a *App) printRootHelp() {
	fmt.Fprint(a.Out, `vv — Varrovox library management & audio studio CLI

Usage:
  vv <command> [subcommand] [flags] [args]

Commands:
  health        Check server health and worker status
  whoami        Show authenticated user, role, token scope, and server summary
  config        Manage server profiles and credentials (~/.config/varrovox/config.toml)
  books         List, inspect, import, prepare, update, link, and bulk-organize books
  series        Create, ensure, merge, order, and tag series
  collections   Create, update, tag, and manage collection items
  authors       Inspect, rename, merge, and swap narrator/author credits
  audio         Voices, pronunciation scan/prep/proposals, render, align, hotfix, package
  lexicon       Read and update book or shared pronunciation lexicons
  script        Read and patch chapter narration scripts
  libraries     Manage external library scans, cleanup suggestions, and ebook/audio matches
  metadata      Search, apply, enrich, and inspect book metadata
  jobs          List, inspect, watch, retry, cancel, remove, and clear background jobs
  discover      Search and import public-domain books (Project Gutenberg / Open Library)
  requests      List, create, update, and delete household book requests
  users         Manage household users and shelf visibility
  api           Make an authenticated raw HTTP request to any server endpoint

Global flags (accepted anywhere before '--'):
  --profile <name>           Config profile to use (env: VARROVOX_PROFILE)
  --url <url>                Varrovox server base URL (env: VARROVOX_URL)
  --token <vv_...>           API bearer token (env: VARROVOX_TOKEN)
  --cf-client-id <id>        Cloudflare Access Service Token Client ID
  --cf-client-secret <sec>   Cloudflare Access Service Token Client Secret
  --json                     Force JSON output (default when stdout is not a TTY)
  --table                    Force human-readable table output
  --fields <a,b,c>           Project top-level JSON fields on output objects/arrays
  --dry-run                  Preview mutations without modifying the server
  -q, --quiet                Suppress progress logs on stderr
  -h, --help                 Show help for a command

Run 'vv <command> --help' for subcommand details.
`)
}

func (a *App) cmdHealth(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv health")
		return nil
	}
	c, cfg, err := a.client()
	if err != nil {
		return err
	}
	var res map[string]any
	if err := c.DoJSON(ctx, http.MethodGet, "/api/health", nil, &res); err != nil {
		return err
	}
	return a.emit(res, func() error {
		workerMode := ""
		workerRunning := ""
		if w, ok := res["worker"].(map[string]any); ok {
			workerMode, _ = w["mode"].(string)
			if r, ok := w["running"].(bool); ok {
				if r {
					workerRunning = "running"
				} else {
					workerRunning = "idle"
				}
			}
		}
		authMode, _ := res["auth_mode"].(string)
		return a.emitKV([][2]string{
			{"URL", cfg.URL},
			{"OK", fmt.Sprintf("%v", res["ok"])},
			{"Auth mode", authMode},
			{"Worker", strings.TrimSpace(workerMode + " " + workerRunning)},
		})
	})
}

func (a *App) cmdWhoami(ctx context.Context, args []string) error {
	if a.Global.Help {
		fmt.Fprintln(a.Out, "Usage: vv whoami")
		return nil
	}
	c, cfg, err := a.client()
	if err != nil {
		return err
	}
	var meta struct {
		AuthMode    string `json:"auth_mode"`
		CurrentUser struct {
			ID          string   `json:"id"`
			DisplayName string   `json:"display_name"`
			Role        string   `json:"role"`
			IsAdmin     bool     `json:"is_admin"`
			AllowedTags []string `json:"allowed_tags"`
			CanDiscover bool     `json:"can_discover"`
			TokenID     string   `json:"token_id,omitempty"`
			TokenScope  string   `json:"token_scope,omitempty"`
		} `json:"current_user"`
		BookCount int `json:"book_count"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/meta", nil, &meta); err != nil {
		return err
	}
	out := map[string]any{
		"profile":      cfg.ProfileName,
		"url":          cfg.URL,
		"auth_mode":    meta.AuthMode,
		"user_id":      meta.CurrentUser.ID,
		"display_name": meta.CurrentUser.DisplayName,
		"role":         meta.CurrentUser.Role,
		"is_admin":     meta.CurrentUser.IsAdmin,
		"allowed_tags": meta.CurrentUser.AllowedTags,
		"can_discover": meta.CurrentUser.CanDiscover,
		"token_id":     meta.CurrentUser.TokenID,
		"token_scope":  meta.CurrentUser.TokenScope,
	}
	return a.emit(out, func() error {
		scope := meta.CurrentUser.TokenScope
		if scope == "" {
			scope = "interactive"
		}
		tags := "all"
		if len(meta.CurrentUser.AllowedTags) > 0 {
			tags = strings.Join(meta.CurrentUser.AllowedTags, ", ")
		}
		return a.emitKV([][2]string{
			{"Profile", cfg.ProfileName},
			{"URL", cfg.URL},
			{"User", fmt.Sprintf("%s (%s)", meta.CurrentUser.ID, meta.CurrentUser.Role)},
			{"Display name", meta.CurrentUser.DisplayName},
			{"Token scope", scope},
			{"Allowed tags", tags},
			{"Auth mode", meta.AuthMode},
		})
	})
}

func (a *App) cmdConfig(args []string) error {
	if len(args) == 0 || (a.Global.Help && len(args) == 0) {
		fmt.Fprint(a.Out, `Usage: vv config <subcommand>

Subcommands:
  init       Initialize or update a profile (--url, --token, --token-stdin, --cf-client-id, --cf-client-secret)
  set        Update fields on the active profile
  show       Show resolved active configuration (secrets redacted unless --show-secrets)
  profiles   List all configured profiles
  use <name> Set the default profile
`)
		return nil
	}
	sub := args[0]
	rest := args[1:]
	cfgPath := a.ConfigPath
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultConfigPath()
		if err != nil {
			return err
		}
	}

	switch sub {
	case "init", "set":
		fs := NewFlagSet("config " + sub)
		var tokenStdin bool
		var makeDefault bool
		fs.Bool(&tokenStdin, "token-stdin", "", false, "Read API token from stdin (avoids shell history)")
		fs.Bool(&makeDefault, "default", "", sub == "init", "Set this profile as default_profile")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv config %s [--profile <name>] [--url <url>] [--token <vv_...> | --token-stdin] [--cf-client-id <id>] [--cf-client-secret <sec>]\n\nFlags:\n%s", sub, fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		cf, err := LoadConfigFile(cfgPath)
		if err != nil {
			return err
		}
		profName := strings.TrimSpace(a.Global.Profile)
		if profName == "" {
			profName = strings.TrimSpace(cf.DefaultProfile)
		}
		if profName == "" {
			profName = "home"
		}
		prof := cf.Profiles[profName]
		if a.Global.URL != "" {
			prof.URL = strings.TrimRight(strings.TrimSpace(a.Global.URL), "/")
		}
		if tokenStdin {
			if a.IsTTY {
				fmt.Fprint(a.Err, "Paste API token and press Enter: ")
			}
			line, err := bufio.NewReader(a.In).ReadString('\n')
			if err != nil && len(line) == 0 {
				return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("read token from stdin: %v", err)}
			}
			prof.Token = strings.TrimSpace(line)
		} else if a.Global.Token != "" {
			prof.Token = strings.TrimSpace(a.Global.Token)
		}
		if a.Global.CFClientID != "" {
			prof.CFClientID = strings.TrimSpace(a.Global.CFClientID)
		}
		if a.Global.CFClientSecret != "" {
			prof.CFClientSecret = strings.TrimSpace(a.Global.CFClientSecret)
		}
		if prof.URL == "" {
			prof.URL = "http://localhost:8080"
		}
		cf.Profiles[profName] = prof
		if makeDefault || cf.DefaultProfile == "" {
			cf.DefaultProfile = profName
		}
		if err := SaveConfigFile(cfgPath, cf); err != nil {
			return err
		}
		res := ResolvedConfig{
			ProfileName:    profName,
			URL:            prof.URL,
			Token:          prof.Token,
			CFClientID:     prof.CFClientID,
			CFClientSecret: prof.CFClientSecret,
			ConfigPath:     cfgPath,
		}.Redacted()
		return a.emit(res, func() error {
			return a.emitKV([][2]string{
				{"Saved profile", res.ProfileName},
				{"Config file", res.ConfigPath},
				{"URL", res.URL},
				{"Token", res.Token},
				{"CF Client ID", res.CFClientID},
				{"CF Secret", res.CFClientSecret},
			})
		})

	case "show":
		fs := NewFlagSet("config show")
		var showSecrets bool
		fs.Bool(&showSecrets, "show-secrets", "", false, "Print unredacted token and CF secret")
		if a.Global.Help {
			fmt.Fprintf(a.Out, "Usage: vv config show [--show-secrets]\n\nFlags:\n%s", fs.FormatUsage())
			return nil
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := a.resolveConfig()
		if err != nil {
			return err
		}
		if !showSecrets {
			res = res.Redacted()
		}
		return a.emit(res, func() error {
			return a.emitKV([][2]string{
				{"Profile", res.ProfileName},
				{"Config file", res.ConfigPath},
				{"URL", res.URL},
				{"Token", res.Token},
				{"CF Client ID", res.CFClientID},
				{"CF Secret", res.CFClientSecret},
			})
		})

	case "profiles":
		if a.Global.Help {
			fmt.Fprintln(a.Out, "Usage: vv config profiles")
			return nil
		}
		cf, err := LoadConfigFile(cfgPath)
		if err != nil {
			return err
		}
		names := make([]string, 0, len(cf.Profiles))
		for k := range cf.Profiles {
			names = append(names, k)
		}
		sort.Strings(names)
		type profSummary struct {
			Name      string `json:"name"`
			Default   bool   `json:"default"`
			URL       string `json:"url"`
			Token     string `json:"token,omitempty"`
			HasCFAuth bool   `json:"has_cf_auth"`
		}
		list := make([]profSummary, 0, len(names))
		for _, n := range names {
			p := cf.Profiles[n]
			list = append(list, profSummary{
				Name:      n,
				Default:   n == cf.DefaultProfile,
				URL:       p.URL,
				Token:     RedactToken(p.Token),
				HasCFAuth: p.CFClientID != "" && p.CFClientSecret != "",
			})
		}
		return a.emit(list, func() error {
			rows := make([][]string, 0, len(list))
			for _, item := range list {
				def := ""
				if item.Default {
					def = "*"
				}
				rows = append(rows, []string{def, item.Name, item.URL, item.Token})
			}
			return a.emitTable([]string{"DEF", "PROFILE", "URL", "TOKEN"}, rows)
		})

	case "use":
		if a.Global.Help {
			fmt.Fprintln(a.Out, "Usage: vv config use <profile-name>")
			return nil
		}
		if len(rest) != 1 {
			return &CLIError{Code: ExitUsage, Message: "usage: vv config use <profile-name>"}
		}
		name := strings.TrimSpace(rest[0])
		cf, err := LoadConfigFile(cfgPath)
		if err != nil {
			return err
		}
		if _, ok := cf.Profiles[name]; !ok {
			return &CLIError{Code: ExitNotFound, Message: fmt.Sprintf("profile %q not found in %s", name, cfgPath)}
		}
		cf.DefaultProfile = name
		if err := SaveConfigFile(cfgPath, cf); err != nil {
			return err
		}
		return a.emit(map[string]any{"default_profile": name}, func() error {
			fmt.Fprintf(a.Out, "Default profile set to %s\n", name)
			return nil
		})

	default:
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown config subcommand %q", sub)}
	}
}

func (a *App) cmdAPI(ctx context.Context, args []string) error {
	fs := NewFlagSet("api")
	var dataStr string
	var dataFile string
	var headers []string
	var contentType string
	fs.String(&dataStr, "data", "d", "", "Raw JSON/text request body")
	fs.String(&dataFile, "data-file", "", "", "Read request body from file ('-' for stdin)")
	fs.StringSlice(&headers, "header", "H", "Extra request header 'Key: Value' (repeatable)")
	fs.String(&contentType, "content-type", "", "", "Content-Type header (defaults to application/json when body is given)")
	if a.Global.Help {
		fmt.Fprintf(a.Out, "Usage: vv api <METHOD> <relative-path> [-d <json> | --data-file <path>] [-H 'K: V']\n\nFlags:\n%s", fs.FormatUsage())
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 2 {
		return &CLIError{Code: ExitUsage, Message: "usage: vv api <METHOD> <relative-path>"}
	}
	method := strings.ToUpper(strings.TrimSpace(pos[0]))
	relPath, err := ValidateRelativeAPIPath(pos[1])
	if err != nil {
		return err
	}
	var bodyBytes []byte
	if dataFile != "" {
		if dataFile == "-" {
			bodyBytes, err = io.ReadAll(a.In)
		} else {
			bodyBytes, err = os.ReadFile(dataFile)
		}
		if err != nil {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("read data-file: %v", err)}
		}
	} else if fs.Changed("data") {
		bodyBytes = []byte(dataStr)
	}
	extra := map[string]string{}
	for _, h := range headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid header %q (expected 'Key: Value')", h)}
		}
		extra[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if a.Global.DryRun && method != http.MethodGet && method != http.MethodHead {
		return a.emitJSON(map[string]any{
			"dry_run": true,
			"method":  method,
			"path":    relPath,
			"body":    string(bodyBytes),
		})
	}
	c, _, err := a.client()
	if err != nil {
		return err
	}
	var body io.Reader
	if len(bodyBytes) > 0 {
		body = bytes.NewReader(bodyBytes)
		if contentType == "" {
			contentType = "application/json"
		}
	}
	raw, respHdr, _, err := c.DoRaw(ctx, method, relPath, body, contentType, extra)
	if err != nil {
		return err
	}
	ct := strings.ToLower(respHdr.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && len(bytes.TrimSpace(raw)) > 0 {
		var parsed any
		if json.Unmarshal(raw, &parsed) == nil {
			return a.emitJSON(parsed)
		}
	}
	return writeRaw(a.Out, raw)
}

func (a *App) handleMaybeWaitJob(ctx context.Context, c *Client, job *db.JobRow, wait bool) error {
	if job == nil {
		return a.emit(map[string]any{"ok": true}, nil)
	}
	if wait && job.ID != "" {
		doneJob, err := c.WaitForJob(ctx, job.ID)
		if doneJob != nil {
			_ = a.emitJob(doneJob)
		}
		return err
	}
	return a.emitJob(job)
}

func (a *App) emitJob(j *db.JobRow) error {
	return a.emit(j, func() error {
		return a.emitKV([][2]string{
			{"Job ID", j.ID},
			{"Kind", j.Kind},
			{"Book", j.BookSlug},
			{"Status", j.Status},
			{"Progress", fmt.Sprintf("%d%% %s", j.ProgressPct, j.ProgressMsg)},
			{"Error", j.Error},
		})
	})
}
