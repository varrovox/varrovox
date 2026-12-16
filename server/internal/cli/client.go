package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/model"
)

const uploadChunkSizeBytes = 32 << 20 // 32 MiB (safely under Cloudflare's 100 MiB cap)

type Client struct {
	BaseURL        string
	Token          string
	CFClientID     string
	CFClientSecret string
	HTTP           *http.Client
	Stderr         io.Writer
	Quiet          bool
}

func NewClient(cfg ResolvedConfig, baseHTTP *http.Client, stderr io.Writer, quiet bool) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid server URL %q (expected http:// or https://)", cfg.URL)}
	}
	baseHost := strings.ToLower(u.Host)
	baseScheme := strings.ToLower(u.Scheme)
	hc := &http.Client{
		// No global Timeout: SSE streams, audio synthesis previews, and multi-GB uploads
		// use per-request contexts rather than a short hard timeout.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if strings.ToLower(req.URL.Host) != baseHost {
				return errCrossHostRedirect
			}
			if baseScheme == "https" && !strings.EqualFold(req.URL.Scheme, "https") {
				return errSchemeDowngradeRedirect
			}
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return nil
		},
	}
	if baseHTTP != nil && baseHTTP.Transport != nil {
		hc.Transport = baseHTTP.Transport
	}
	return &Client{
		BaseURL:        strings.TrimRight(cfg.URL, "/"),
		Token:          cfg.Token,
		CFClientID:     cfg.CFClientID,
		CFClientSecret: cfg.CFClientSecret,
		HTTP:           hc,
		Stderr:         stderr,
		Quiet:          quiet,
	}, nil
}

var (
	errCrossHostRedirect       = errors.New("cross-host redirect blocked")
	errSchemeDowngradeRedirect = errors.New("https to http redirect downgrade blocked")
)

// ValidateRelativeAPIPath enforces that user-supplied paths for `vv api` stay strictly
// on the configured Varrovox host so bearer and CF tokens can never be exfiltrated.
func ValidateRelativeAPIPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return "", &CLIError{
			Code:    ExitUsage,
			Message: fmt.Sprintf("path %q must be a relative path starting with '/' (not a full URL)", p),
		}
	}
	parsed, err := url.Parse(p)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return "", &CLIError{
			Code:    ExitUsage,
			Message: fmt.Sprintf("path %q must not include a scheme or host", p),
		}
	}
	return p, nil
}

func (c *Client) applyHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "vv-cli/1.0")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.CFClientID != "" {
		req.Header.Set("CF-Access-Client-Id", c.CFClientID)
	}
	if c.CFClientSecret != "" {
		req.Header.Set("CF-Access-Client-Secret", c.CFClientSecret)
	}
}

func isCloudflareLoginResponse(resp *http.Response, body []byte) bool {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := strings.ToLower(resp.Header.Get("Location"))
		if strings.Contains(loc, "cloudflareaccess.com") || strings.Contains(loc, "/cdn-cgi/access/login") {
			return true
		}
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		lower := strings.ToLower(string(body))
		if strings.Contains(lower, "cloudflare access") || strings.Contains(lower, "cdn-cgi/access") {
			return true
		}
	}
	return false
}

func (c *Client) DoRaw(ctx context.Context, method, relPath string, body io.Reader, contentType string, extraHeaders map[string]string) ([]byte, http.Header, int, error) {
	relPath, err := ValidateRelativeAPIPath(relPath)
	if err != nil {
		return nil, nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+relPath, body)
	if err != nil {
		return nil, nil, 0, err
	}
	c.applyHeaders(req)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, errCrossHostRedirect) {
			return nil, nil, http.StatusFound, &CLIError{
				Code:    ExitAuth,
				Status:  http.StatusFound,
				Message: "authentication required: server redirected to another host (check Cloudflare Access service token or URL)",
			}
		}
		return nil, nil, 0, &CLIError{Code: ExitError, Message: fmt.Sprintf("request %s %s failed: %v", method, relPath, err)}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.Header, resp.StatusCode, &CLIError{Code: ExitError, Message: fmt.Sprintf("read response: %v", err)}
	}
	if isCloudflareLoginResponse(resp, data) {
		return nil, resp.Header, resp.StatusCode, &CLIError{
			Code:    ExitAuth,
			Status:  resp.StatusCode,
			Message: "blocked by Cloudflare Access login; configure cf_client_id and cf_client_secret (or connect over LAN/Tailscale)",
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &errBody) == nil && strings.TrimSpace(errBody.Error) != "" {
			msg = errBody.Error
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return data, resp.Header, resp.StatusCode, &CLIError{
			Code:    ExitCodeForHTTPStatus(resp.StatusCode),
			Status:  resp.StatusCode,
			Message: msg,
		}
	}
	return data, resp.Header, resp.StatusCode, nil
}

func (c *Client) DoJSON(ctx context.Context, method, relPath string, reqBody any, dst any) error {
	var body io.Reader
	ct := ""
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
		ct = "application/json"
	}
	data, _, _, err := c.DoRaw(ctx, method, relPath, body, ct, nil)
	if err != nil {
		return err
	}
	if dst == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return &CLIError{Code: ExitError, Message: fmt.Sprintf("decode JSON from %s %s: %v", method, relPath, err)}
	}
	return nil
}

func (c *Client) UploadMultipartFile(ctx context.Context, relPath, fieldName, filePath string, extraFields map[string]string, dst any) error {
	f, err := os.Open(filePath)
	if err != nil {
		return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("open %s: %v", filePath, err)}
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer f.Close()
		defer pw.Close()
		for k, v := range extraFields {
			if err := mw.WriteField(k, v); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		part, err := mw.CreateFormFile(fieldName, filepath.Base(filePath))
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, f); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = mw.Close()
	}()
	defer func() {
		_ = pr.Close()
		<-done
	}()

	data, _, _, err := c.DoRaw(ctx, http.MethodPost, relPath, pr, mw.FormDataContentType(), nil)
	if err != nil {
		return err
	}
	if dst != nil && len(bytes.TrimSpace(data)) > 0 {
		return json.Unmarshal(data, dst)
	}
	return nil
}

// UploadChunkedSession uploads one or more local files into a server upload session
// in 32 MiB chunks, cleaning up the server session on any failure.
func (c *Client) UploadChunkedSession(ctx context.Context, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", &CLIError{Code: ExitUsage, Message: "at least one file path is required"}
	}
	// Detect duplicate basenames (server stores files flat in the session dir).
	seen := map[string]string{}
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return "", &CLIError{Code: ExitUsage, Message: fmt.Sprintf("stat %s: %v", p, err)}
		}
		if st.IsDir() {
			return "", &CLIError{Code: ExitUsage, Message: fmt.Sprintf("%s is a directory; pass explicit file paths", p)}
		}
		base := strings.ToLower(filepath.Base(p))
		if prev, dup := seen[base]; dup {
			return "", &CLIError{
				Code:    ExitUsage,
				Message: fmt.Sprintf("duplicate filename %q across %q and %q; rename files before uploading", filepath.Base(p), prev, p),
			}
		}
		seen[base] = p
	}

	var initRes struct {
		UploadID      string `json:"upload_id"`
		MaxChunkBytes int64  `json:"max_chunk_bytes"`
	}
	if err := c.DoJSON(ctx, http.MethodPost, "/api/uploads/init", nil, &initRes); err != nil {
		return "", err
	}
	if initRes.UploadID == "" {
		return "", &CLIError{Code: ExitError, Message: "server did not return upload_id"}
	}
	chunkSize := int64(uploadChunkSizeBytes)
	if initRes.MaxChunkBytes > 0 && initRes.MaxChunkBytes < chunkSize {
		chunkSize = initRes.MaxChunkBytes
	}

	cleanup := func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _, _, _ = c.DoRaw(bgCtx, http.MethodDelete, "/api/uploads/"+url.PathEscape(initRes.UploadID), nil, "", nil)
	}

	buf := make([]byte, chunkSize)
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			cleanup()
			return "", &CLIError{Code: ExitUsage, Message: fmt.Sprintf("open %s: %v", p, err)}
		}
		base := filepath.Base(p)
		var offset int64
		for {
			n, rerr := io.ReadFull(f, buf)
			if errors.Is(rerr, io.EOF) {
				if offset == 0 {
					// Send empty 0-byte chunk only if file is empty (likely rejected by server).
					q := url.Values{"filename": {base}, "offset": {"0"}}
					_, _, _, uerr := c.DoRaw(ctx, http.MethodPost, "/api/uploads/"+url.PathEscape(initRes.UploadID)+"/chunk?"+q.Encode(), bytes.NewReader(nil), "application/octet-stream", nil)
					if uerr != nil {
						_ = f.Close()
						cleanup()
						return "", uerr
					}
				}
				break
			}
			if rerr != nil && !errors.Is(rerr, io.ErrUnexpectedEOF) {
				_ = f.Close()
				cleanup()
				return "", fmt.Errorf("read %s: %w", p, rerr)
			}
			q := url.Values{
				"filename": {base},
				"offset":   {strconv.FormatInt(offset, 10)},
			}
			_, _, _, uerr := c.DoRaw(ctx, http.MethodPost, "/api/uploads/"+url.PathEscape(initRes.UploadID)+"/chunk?"+q.Encode(), bytes.NewReader(buf[:n]), "application/octet-stream", nil)
			if uerr != nil {
				_ = f.Close()
				cleanup()
				return "", uerr
			}
			offset += int64(n)
			if errors.Is(rerr, io.ErrUnexpectedEOF) {
				break
			}
		}
		_ = f.Close()
	}
	return initRes.UploadID, nil
}

func (c *Client) logProgress(msg string) {
	if !c.Quiet && c.Stderr != nil && strings.TrimSpace(msg) != "" {
		fmt.Fprintln(c.Stderr, msg)
	}
}

func (c *Client) openSSE(ctx context.Context) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/events", nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if isCloudflareLoginResponse(resp, body) {
			return nil, &CLIError{Code: ExitAuth, Status: resp.StatusCode, Message: "blocked by Cloudflare Access login"}
		}
		return nil, &CLIError{Code: ExitCodeForHTTPStatus(resp.StatusCode), Status: resp.StatusCode, Message: strings.TrimSpace(string(body))}
	}
	return resp, nil
}

type sseEvent struct {
	Event string
	Data  []byte
}

// readSSEEvents streams SSE events using bufio.Reader.ReadBytes('\n') with no 64 KiB cap
// so large JobRow payloads (e.g. scan.json embedded in ResultJSON) never fail.
func readSSEEvents(ctx context.Context, r io.Reader, out chan<- sseEvent) {
	defer close(out)
	br := bufio.NewReaderSize(r, 64*1024)
	var curEvent string
	var dataBuf bytes.Buffer
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			s := strings.TrimRight(string(line), "\r\n")
			switch {
			case s == "":
				if dataBuf.Len() > 0 {
					ev := sseEvent{Event: curEvent, Data: append([]byte(nil), dataBuf.Bytes()...)}
					dataBuf.Reset()
					select {
					case out <- ev:
					case <-ctx.Done():
						return
					}
				}
				curEvent = ""
			case strings.HasPrefix(s, ":"):
				// comment / heartbeat
			case strings.HasPrefix(s, "event:"):
				curEvent = strings.TrimSpace(strings.TrimPrefix(s, "event:"))
			case strings.HasPrefix(s, "data:"):
				if dataBuf.Len() > 0 {
					dataBuf.WriteByte('\n')
				}
				dataBuf.WriteString(strings.TrimSpace(strings.TrimPrefix(s, "data:")))
			}
		}
		if err != nil {
			return
		}
	}
}

// WaitForJob waits cleanly for a job to reach a terminal status ("done", "failed", "cancelled").
// Opens /api/events FIRST before checking GET /api/jobs/{id} to avoid missing fast completions,
// and polls GET /api/jobs/{id} periodically as a safety net against dropped SSE events.
func (c *Client) WaitForJob(ctx context.Context, jobID string) (*model.JobRow, error) {
	sseCtx, cancelSSE := context.WithCancel(ctx)
	defer cancelSSE()

	var eventsCh chan sseEvent
	resp, sseErr := c.openSSE(sseCtx)
	if sseErr == nil {
		defer resp.Body.Close()
		eventsCh = make(chan sseEvent, 32)
		go readSSEEvents(sseCtx, resp.Body, eventsCh)
	}

	checkOnce := func() (*model.JobRow, error) {
		var j model.JobRow
		if err := c.DoJSON(ctx, http.MethodGet, "/api/jobs/"+url.PathEscape(jobID), nil, &j); err != nil {
			return nil, err
		}
		return &j, nil
	}

	lastLog := ""
	logJob := func(j *model.JobRow) {
		msg := fmt.Sprintf("[%s] %s (%d%%) %s", j.Kind, j.Status, j.ProgressPct, j.ProgressMsg)
		if msg != lastLog {
			lastLog = msg
			c.logProgress(strings.TrimSpace(msg))
		}
	}

	finish := func(j *model.JobRow) (*model.JobRow, error) {
		logJob(j)
		if j.Status == model.JobStatusDone {
			return j, nil
		}
		errMsg := j.Error
		if errMsg == "" {
			errMsg = fmt.Sprintf("job %s %s", j.ID, j.Status)
		}
		return j, &CLIError{Code: ExitJobFailed, Message: errMsg}
	}

	// Check current state AFTER SSE subscription is established.
	if cur, err := checkOnce(); err == nil {
		if model.IsTerminalJobStatus(cur.Status) {
			return finish(cur)
		}
		logJob(cur)
	} else if sseErr != nil {
		return nil, err
	}

	pollInterval := 10 * time.Second
	if eventsCh == nil {
		pollInterval = 2 * time.Second
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, &CLIError{Code: ExitError, Message: ctx.Err().Error()}
		case ev, ok := <-eventsCh:
			if !ok {
				// SSE stream closed; switch to faster polling fallback.
				eventsCh = nil
				ticker.Reset(2 * time.Second)
				if cur, err := checkOnce(); err == nil && model.IsTerminalJobStatus(cur.Status) {
					return finish(cur)
				}
				continue
			}
			if ev.Event != "job_updated" {
				continue
			}
			var j model.JobRow
			if err := json.Unmarshal(ev.Data, &j); err != nil || j.ID != jobID {
				continue
			}
			if model.IsTerminalJobStatus(j.Status) {
				return finish(&j)
			}
			logJob(&j)
		case <-ticker.C:
			cur, err := checkOnce()
			if err != nil {
				return nil, err
			}
			if model.IsTerminalJobStatus(cur.Status) {
				return finish(cur)
			}
			logJob(cur)
		}
	}
}

func (c *Client) WaitForLibraryScan(ctx context.Context, rootID string) (map[string]any, error) {
	sseCtx, cancelSSE := context.WithCancel(ctx)
	defer cancelSSE()

	var eventsCh chan sseEvent
	if resp, err := c.openSSE(sseCtx); err == nil {
		defer resp.Body.Close()
		eventsCh = make(chan sseEvent, 32)
		go readSSEEvents(sseCtx, resp.Body, eventsCh)
	}

	checkDone := func() (map[string]any, bool, error) {
		var rawRes map[string]any
		if err := c.DoJSON(ctx, http.MethodGet, "/api/libraries", nil, &rawRes); err != nil {
			return nil, false, err
		}
		rawBytes, _ := json.Marshal(rawRes["roots"])
		var roots []model.LibraryRootRow
		_ = json.Unmarshal(rawBytes, &roots)
		for _, r := range roots {
			if rootID != "" && r.ID != rootID {
				continue
			}
			if r.Status == "scanning" {
				return rawRes, false, nil
			}
		}
		return rawRes, true, nil
	}

	// Perform an immediate poll after subscribing to SSE so scans that finished during
	// the race window between POST /api/libraries/scan and SSE connect return right away.
	if res, done, err := checkDone(); err == nil && done {
		return res, nil
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, &CLIError{Code: ExitError, Message: ctx.Err().Error()}
		case ev, ok := <-eventsCh:
			if !ok {
				eventsCh = nil
				continue
			}
			if ev.Event == "library_scan_progress" {
				var p model.LibraryScanProgressEvent
				if json.Unmarshal(ev.Data, &p) == nil {
					if rootID != "" && p.RootID != "" && p.RootID != rootID {
						continue
					}
					label := p.Name
					if label == "" {
						label = p.RootID
					}
					if p.Error != "" {
						c.logProgress(fmt.Sprintf("[scan] %s: %s (%s)", label, p.Status, p.Error))
					} else if p.Status != "" {
						c.logProgress(fmt.Sprintf("[scan] %s: %s", label, p.Status))
					}
					if p.Status != "" && p.Status != "scanning" {
						res, isDone, err := checkDone()
						if err == nil && isDone {
							return res, nil
						}
					}
				}
			}
		case <-ticker.C:
			res, done, err := checkDone()
			if err != nil {
				return nil, err
			}
			if done {
				return res, nil
			}
		}
	}
}
