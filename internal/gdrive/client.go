package gdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type APIError struct {
	Op           string
	StatusCode   int
	Reason, Body string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("drive %s error (%d): %s", e.Op, e.StatusCode, e.Body)
}

func (e *APIError) Is(target error) bool { return e.StatusCode == 404 && target == fs.ErrNotExist }

func driveReadError(op string, status int, body []byte) error {
	e := &APIError{Op: op, StatusCode: status, Body: string(body)}
	var data struct {
		Error struct{ Errors []struct{ Reason string } }
	}
	if json.Unmarshal(body, &data) == nil && len(data.Error.Errors) > 0 {
		e.Reason = data.Error.Errors[0].Reason
	}
	return e
}

// IsBatchIsolatable requires every failure in a joined error to be item-specific.
func IsBatchIsolatable(err error) bool {
	if err == nil {
		return false
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range multi.Unwrap() {
			if !IsBatchIsolatable(child) {
				return false
			}
		}
		return true
	}
	if inner := errors.Unwrap(err); inner != nil {
		return IsBatchIsolatable(inner)
	}
	e, ok := err.(*APIError)
	if !ok {
		return false
	}
	switch e.StatusCode {
	case 400, 404:
		return true
	case 403:
		reason := strings.ToLower(e.Reason)
		if reason == "" {
			reason = strings.ToLower(e.Body)
		}
		return !strings.Contains(reason, "limit") && !strings.Contains(reason, "quota") && !strings.Contains(reason, "resource_exhausted")
	}
	return false
}

const FolderMimeType = "application/vnd.google-apps.folder"
const ShortcutMimeType = "application/vnd.google-apps.shortcut"

type FileMeta struct {
	Parents         []string `json:"parents,omitempty"`
	Trashed         bool     `json:"trashed,omitempty"`
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	MimeType        string   `json:"mimeType"`
	Size            int64    `json:"size,string"`
	ModifiedTime    string   `json:"modifiedTime"`
	ThumbnailLink   string   `json:"thumbnailLink,omitempty"`
	ShortcutDetails *struct {
		TargetID       string `json:"targetId"`
		TargetMimeType string `json:"targetMimeType"`
	} `json:"shortcutDetails,omitempty"`
}

type Client struct {
	tokens       *TokenProvider
	httpClient   *http.Client
	streamClient *http.Client

	apiCalls   atomic.Int64
	rangeCalls atomic.Int64
	rangeBytes atomic.Int64
}

func NewClient(tokens *TokenProvider) *Client {
	transport := &http.Transport{
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &Client{
		tokens: tokens,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   60 * time.Second,
		},
		streamClient: &http.Client{
			Transport: transport,
			Timeout:   0, // long audio streams must not be cut by a total timeout
		},
	}
}

func (c *Client) Stats() (apiCalls, rangeCalls, rangeBytes int64) {
	return c.apiCalls.Load(), c.rangeCalls.Load(), c.rangeBytes.Load()
}

func (c *Client) ClientEmail() string {
	return c.tokens.ClientEmail()
}

func (c *Client) doAuthedWith(ctx context.Context, hc *http.Client, req *http.Request) (*http.Response, error) {
	tok, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	c.apiCalls.Add(1)
	return hc.Do(req)
}

func (c *Client) doAuthed(ctx context.Context, req *http.Request) (*http.Response, error) {
	return c.doAuthedWith(ctx, c.httpClient, req)
}

func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusInternalServerError ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func (c *Client) doAuthedRetryWith(ctx context.Context, hc *http.Client, buildReq func() (*http.Request, error)) (*http.Response, error) {
	refreshed := false
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		req, err := buildReq()
		if err != nil {
			return nil, err
		}
		resp, err := c.doAuthedWith(ctx, hc, req)
		if err == nil {
			if resp.StatusCode == 401 && !refreshed {
				resp.Body.Close()
				c.tokens.Invalidate(strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))
				refreshed = true
				attempt--
				continue
			}
			if !isRetryableStatus(resp.StatusCode) || attempt == 2 {
				return resp, nil
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
		} else {
			lastErr = err
			if ctx.Err() != nil || attempt == 2 {
				return nil, err
			}
		}
		backoff := time.Duration(250*(1<<attempt)) * time.Millisecond
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
	}
	return nil, lastErr
}

func (c *Client) doAuthedRetry(ctx context.Context, buildReq func() (*http.Request, error)) (*http.Response, error) {
	return c.doAuthedRetryWith(ctx, c.httpClient, buildReq)
}

func (c *Client) GetFileMeta(ctx context.Context, fileID string) (*FileMeta, error) {
	u := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s?fields=id,name,mimeType,size,modifiedTime,shortcutDetails&supportsAllDrives=true",
		url.PathEscape(fileID))
	resp, err := c.doAuthedRetry(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, driveReadError("meta", resp.StatusCode, body)
	}
	var m FileMeta
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func (c *Client) ListChildren(ctx context.Context, folderID string) ([]FileMeta, error) {
	return c.listFiles(ctx, parentQuery(folderID))
}

func parentQuery(id string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(id) + "' in parents"
}

func (c *Client) ListChildrenBatch(ctx context.Context, folderIDs []string) (map[string][]FileMeta, error) {
	out := make(map[string][]FileMeta)
	var parts []string
	for _, id := range folderIDs {
		if _, ok := out[id]; !ok {
			out[id] = nil
			parts = append(parts, parentQuery(id))
		}
	}
	if len(parts) == 0 {
		return out, nil
	}
	files, err := c.listFiles(ctx, "("+strings.Join(parts, " or ")+")")
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		for _, p := range f.Parents {
			if _, ok := out[p]; ok {
				out[p] = append(out[p], f)
			}
		}
	}
	return out, nil
}

func (c *Client) listFiles(ctx context.Context, query string) ([]FileMeta, error) {
	var all []FileMeta
	pageToken := ""
	for {
		params := url.Values{}
		params.Set("q", query+" and trashed = false")
		params.Set("fields", "nextPageToken,files(id,name,mimeType,size,modifiedTime,shortcutDetails,parents,trashed)")
		params.Set("pageSize", "1000")
		params.Set("supportsAllDrives", "true")
		params.Set("includeItemsFromAllDrives", "true")
		if pageToken != "" {
			params.Set("pageToken", pageToken)
		}

		u := "https://www.googleapis.com/drive/v3/files?" + params.Encode()
		resp, err := c.doAuthedRetry(ctx, func() (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		})
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, driveReadError("list", resp.StatusCode, body)
		}

		var page struct {
			NextPageToken string     `json:"nextPageToken"`
			Files         []FileMeta `json:"files"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Files...)
		if page.NextPageToken == "" {
			break
		}
		pageToken = page.NextPageToken
	}

	return all, nil
}

type ChangeMeta struct {
	FileID  string    `json:"fileId"`
	Removed bool      `json:"removed"`
	File    *FileMeta `json:"file,omitempty"`
}

func (c *Client) changePage(ctx context.Context, path string, q url.Values, dst any) error {
	q.Set("supportsAllDrives", "true")
	u := "https://www.googleapis.com/drive/v3/changes" + path + "?" + q.Encode()
	resp, err := c.doAuthedRetry(ctx, func() (*http.Request, error) { return http.NewRequestWithContext(ctx, http.MethodGet, u, nil) })
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return driveReadError("changes", resp.StatusCode, errBody)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(dst)
}

func (c *Client) GetStartPageToken(ctx context.Context) (string, error) {
	var page struct{ StartPageToken string }
	err := c.changePage(ctx, "/startPageToken", url.Values{}, &page)
	if err == nil && page.StartPageToken == "" {
		err = fmt.Errorf("missing Drive start token")
	}
	return page.StartPageToken, err
}

func (c *Client) ListChanges(ctx context.Context, pageToken string, maxChanges int) ([]ChangeMeta, string, bool, error) {
	var changes []ChangeMeta
	for {
		q := url.Values{
			"pageToken":                 {pageToken},
			"pageSize":                  {"1000"},
			"includeItemsFromAllDrives": {"true"},
			"fields":                    {"nextPageToken,newStartPageToken,changes(fileId,removed,file(id,parents,trashed,mimeType,name))"},
		}
		var page struct {
			NextPageToken, NewStartPageToken string
			Changes                          []ChangeMeta
		}
		if err := c.changePage(ctx, "", q, &page); err != nil {
			return nil, "", false, err
		}
		if len(changes)+len(page.Changes) > maxChanges {
			return nil, "", true, nil
		}
		changes = append(changes, page.Changes...)
		if page.NextPageToken == "" {
			if page.NewStartPageToken == "" {
				return nil, "", false, fmt.Errorf("missing Drive changes token")
			}
			return changes, page.NewStartPageToken, false, nil
		}
		pageToken = page.NextPageToken
	}
}

var contentRangePattern = regexp.MustCompile("^bytes ([0-9]+)-([0-9]+)/([0-9]+)$")

// FetchRange fetches [start, end] inclusive bytes of a Google Drive file.
func (c *Client) FetchRange(ctx context.Context, fileID string, start, end int64) ([]byte, error) {
	if start < 0 || end < start || end-start == 1<<63-1 {
		return nil, fmt.Errorf("invalid byte range")
	}
	u := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s?alt=media&supportsAllDrives=true",
		url.PathEscape(fileID))
	rangeHdr := "bytes=" + strconv.FormatInt(start, 10) + "-" + strconv.FormatInt(end, 10)

	resp, err := c.doAuthedRetry(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Range", rangeHdr)
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if start > 0 && resp.StatusCode == 200 {
		return nil, fmt.Errorf("drive ignored range")
	}
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, driveReadError("range", resp.StatusCode, errBody)
	}

	if resp.StatusCode == http.StatusPartialContent {
		headers := resp.Header.Values("Content-Range")
		if len(headers) != 1 {
			return nil, fmt.Errorf("expected one Content-Range header")
		}
		parts := contentRangePattern.FindStringSubmatch(headers[0])
		if parts == nil {
			return nil, fmt.Errorf("invalid Content-Range: %q", headers[0])
		}
		lo, e1 := strconv.ParseInt(parts[1], 10, 64)
		hi, e2 := strconv.ParseInt(parts[2], 10, 64)
		total, e3 := strconv.ParseInt(parts[3], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil || lo != start || total <= start || hi != min(end, total-1) {
			return nil, fmt.Errorf("unexpected Content-Range %q for %s", headers[0], rangeHdr)
		}
		end = hi
	}
	// Pre-allocate exact expected slice capacity to avoid repeated io.ReadAll doublings
	wantCap := end - start + 1
	if resp.ContentLength > 0 && resp.ContentLength < wantCap {
		wantCap = resp.ContentLength
	}
	if wantCap < 0 || wantCap > 32<<20 {
		wantCap = 64 * 1024
	}
	buf := bytes.NewBuffer(make([]byte, 0, wantCap))
	if _, err := io.Copy(buf, io.LimitReader(resp.Body, end-start+1)); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	if int64(len(data)) != end-start+1 {
		return nil, fmt.Errorf("short range body: got %d, want %d", len(data), end-start+1)
	}
	if resp.StatusCode == http.StatusPartialContent {
		if _, err := io.ReadFull(resp.Body, make([]byte, 1)); err != io.EOF {
			return nil, fmt.Errorf("response exceeds Content-Range or failed to end cleanly")
		}
	}
	c.rangeCalls.Add(1)
	c.rangeBytes.Add(int64(len(data)))
	return data, nil
}

// OpenStream opens a streaming reader for a whole Google Drive file (used for standalone images or TXT).
func (c *Client) OpenStream(ctx context.Context, fileID string) (io.ReadCloser, string, int64, error) {
	u := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s?alt=media&supportsAllDrives=true",
		url.PathEscape(fileID))
	resp, err := c.doAuthedRetryWith(ctx, c.streamClient, func() (*http.Request, error) { return http.NewRequestWithContext(ctx, http.MethodGet, u, nil) })
	if err != nil {
		return nil, "", 0, err
	}
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, "", 0, driveReadError("stream", resp.StatusCode, errBody)
	}
	return resp.Body, resp.Header.Get("Content-Type"), resp.ContentLength, nil
}

// OpenRangeStream opens a streaming response for a Drive file with an optional Range header.
// Uses streamClient (Timeout=0); retries 429/5xx only while establishing the connection.
// Caller must close resp.Body.
func (c *Client) OpenRangeStream(ctx context.Context, fileID, rangeHeader string) (*http.Response, error) {
	u := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s?alt=media&supportsAllDrives=true", url.PathEscape(fileID))
	resp, err := c.doAuthedRetryWith(ctx, c.streamClient, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	if rangeHeader != "" {
		c.rangeCalls.Add(1)
	}
	resp.Body = &countBody{resp.Body, c}
	return resp, nil
}

// CreateFolder creates a subfolder inside parentID (uses 0 storage quota).
func (c *Client) CreateFolder(ctx context.Context, parentID, name string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"name":     name,
		"mimeType": FolderMimeType,
		"parents":  []string{parentID},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://www.googleapis.com/drive/v3/files?fields=id&supportsAllDrives=true",
		bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doAuthed(ctx, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", driveReadError("create folder", resp.StatusCode, raw)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// MoveAndRenameFile moves a file from oldParentID to newParentID and optionally renames it.
func (c *Client) MoveAndRenameFile(ctx context.Context, fileID, oldParentID, newParentID, newName string) error {
	params := url.Values{}
	params.Set("supportsAllDrives", "true")
	if newParentID != "" && newParentID != oldParentID {
		params.Set("addParents", newParentID)
		if oldParentID != "" {
			params.Set("removeParents", oldParentID)
		}
	}
	u := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s?%s", url.PathEscape(fileID), params.Encode())
	meta := map[string]any{}
	if newName != "" {
		meta["name"] = newName
	}
	body, _ := json.Marshal(meta)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doAuthed(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return driveReadError("move/rename", resp.StatusCode, raw)
	}
	return nil
}

type countBody struct {
	io.ReadCloser
	c *Client
}

func (b *countBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	b.c.rangeBytes.Add(int64(n))
	return n, e
}
