package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

const (
	ExitOK        = 0
	ExitError     = 1
	ExitUsage     = 2
	ExitAuth      = 3
	ExitNotFound  = 4
	ExitConflict  = 5
	ExitJobFailed = 6
)

type CLIError struct {
	Code    int
	Status  int
	Message string
}

func (e *CLIError) Error() string {
	return e.Message
}

func ExitCodeForError(err error) int {
	if err == nil {
		return ExitOK
	}
	var ce *CLIError
	if errors.As(err, &ce) && ce.Code != 0 {
		return ce.Code
	}
	return ExitError
}

func ExitCodeForHTTPStatus(status int) int {
	switch status {
	case 401, 403:
		return ExitAuth
	case 404:
		return ExitNotFound
	case 409:
		return ExitConflict
	default:
		return ExitError
	}
}

func (a *App) useJSON() bool {
	if a.Global.JSON {
		return true
	}
	if a.Global.Table {
		return false
	}
	return !a.IsTTY
}

func (a *App) printError(err error) {
	if err == nil {
		return
	}
	var ce *CLIError
	status := 0
	msg := err.Error()
	if errors.As(err, &ce) {
		status = ce.Status
		msg = ce.Message
	}
	if a.useJSON() {
		payload := map[string]any{"error": msg}
		if status > 0 {
			payload["status"] = status
		}
		enc := json.NewEncoder(a.Err)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(payload)
		return
	}
	fmt.Fprintf(a.Err, "error: %s\n", msg)
}

func (a *App) emitJSON(v any) error {
	out := v
	if strings.TrimSpace(a.Global.Fields) != "" {
		projected, err := projectFields(v, parseCSV(a.Global.Fields))
		if err != nil {
			return err
		}
		out = projected
	}
	enc := json.NewEncoder(a.Out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func (a *App) emitDryRun(method, relPath string, payload any) error {
	out := map[string]any{
		"dry_run": true,
		"method":  method,
		"path":    relPath,
	}
	if payload != nil {
		out["payload"] = payload
	}
	return a.emitJSON(out)
}

func (a *App) emitTable(headers []string, rows [][]string) error {
	tw := tabwriter.NewWriter(a.Out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	return tw.Flush()
}

func (a *App) emit(v any, tableFn func() error) error {
	if a.useJSON() || tableFn == nil {
		return a.emitJSON(v)
	}
	return tableFn()
}

func (a *App) emitKV(pairs [][2]string) error {
	tw := tabwriter.NewWriter(a.Out, 0, 2, 2, ' ', 0)
	for _, p := range pairs {
		if p[1] == "" {
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\n", p[0], p[1])
	}
	return tw.Flush()
}

func projectFields(v any, fields []string) (any, error) {
	if len(fields) == 0 {
		return v, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return v, err
	}
	return projectValue(generic, fields), nil
}

func projectValue(v any, fields []string) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				out = append(out, pickMap(m, fields))
			} else {
				out = append(out, item)
			}
		}
		return out
	case map[string]any:
		return pickMap(x, fields)
	default:
		return v
	}
}

func pickMap(m map[string]any, fields []string) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		if val, ok := m[f]; ok {
			out[f] = val
		}
	}
	return out
}

func parseCSV(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func truncate(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes || maxRunes <= 1 {
		return string(r)
	}
	return string(r[:maxRunes-1]) + "…"
}

func fmtDurationShort(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	sec := ms / 1000
	h := sec / 3600
	m := (sec % 3600) / 60
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", sec)
}

func writeRaw(w io.Writer, b []byte) error {
	_, err := w.Write(b)
	return err
}
