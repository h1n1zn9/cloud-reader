package archiver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"

	"cloud-reader/internal/sources"
)

const maxImageBytes = 15 << 20

// errIgnoredImage marks a downloaded tracking pixel / placeholder. It is
// not a missing illustration and must not fail a volume.
var errIgnoredImage = errors.New("ignored tracking/placeholder image")

// errPermanentImage marks failures that retrying the same URL will not
// fix (404/410, oversize, undecodable). Such URLs enter a cooldown so a
// book with the same dead image in many chapters does not hammer the
// host or stall every chapter on the same permanent error.
var errPermanentImage = errors.New("permanent image error")

const (
	permanentImageCooldown = 30 * time.Minute
	forbiddenImageCooldown = 10 * time.Minute
)

type imageFailure struct {
	until time.Time
	err   string
}

func isPermanentImageStatus(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusNotFound,
		http.StatusGone, http.StatusUnavailableForLegalReasons:
		return true
	}
	return false
}

func (m *Manager) imageNow() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc()
	}
	return time.Now()
}

// imageCooldownRemaining returns >0 while url is in permanent-error cooldown.
func (m *Manager) imageCooldownRemaining(rawURL string) (time.Duration, string) {
	m.imageFailMu.Lock()
	defer m.imageFailMu.Unlock()
	f, ok := m.imageFailures[rawURL]
	if !ok {
		return 0, ""
	}
	rem := f.until.Sub(m.imageNow())
	if rem <= 0 {
		delete(m.imageFailures, rawURL)
		return 0, ""
	}
	return rem, f.err
}

func (m *Manager) recordImageCooldown(rawURL string, cooldown time.Duration, err error) {
	if cooldown <= 0 || rawURL == "" {
		return
	}
	m.imageFailMu.Lock()
	defer m.imageFailMu.Unlock()
	if m.imageFailures == nil {
		m.imageFailures = make(map[string]imageFailure)
	}
	// Bound memory: drop expired entries when the cache grows.
	if len(m.imageFailures) > 4096 {
		now := m.imageNow()
		for k, f := range m.imageFailures {
			if !f.until.After(now) {
				delete(m.imageFailures, k)
			}
		}
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	m.imageFailures[rawURL] = imageFailure{until: m.imageNow().Add(cooldown), err: msg}
}

// validateImageBytes checks magic bytes and (for jpeg/png/gif) decodability.
// Returns canonical MIME type.
func validateImageBytes(b []byte) (string, error) {
	if len(b) < 12 {
		return "", fmt.Errorf("圖片太小 (%d bytes)", len(b))
	}
	ct := ""
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		ct = "image/jpeg"
	case bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		ct = "image/png"
	case bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a")):
		ct = "image/gif"
	case bytes.HasPrefix(b, []byte("RIFF")) && string(b[8:12]) == "WEBP":
		ct = "image/webp"
	case string(b[4:8]) == "ftyp" && (strings.HasPrefix(string(b[8:12]), "avif") || strings.HasPrefix(string(b[8:12]), "avis")):
		ct = "image/avif"
	default:
		return "", fmt.Errorf("%w: 回傳內容不是圖片 (前綴 %q)", errPermanentImage, string(b[:min(16, len(b))]))
	}
	if ct == "image/jpeg" || ct == "image/png" || ct == "image/gif" {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			return "", fmt.Errorf("%w: 圖片解碼失敗: %v", errPermanentImage, err)
		}
		if cfg.Width <= 1 && cfg.Height <= 1 {
			return "", errIgnoredImage
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 20000 || cfg.Height > 20000 {
			return "", fmt.Errorf("%w: 圖片尺寸異常 %dx%d", errPermanentImage, cfg.Width, cfg.Height)
		}
		_ = format
	}
	return ct, nil
}

func retryAfter(resp *http.Response) time.Duration {
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// fetchImageCandidates tries each candidate URL with referer strategies,
// retrying transient failures. Never returns non-image bytes.
func (m *Manager) fetchImageCandidates(ctx context.Context, candidates []string, sourceID int64, referer string) ([]byte, string, error) {
	var srcBase string
	if m.srcMgr != nil {
		if src, ok := m.srcMgr.GetSource(sourceID); ok {
			srcBase = src.BaseURL
		}
	}
	src := struct{ BaseURL string }{BaseURL: srcBase}
	referers := []string{referer}
	if src.BaseURL != "" {
		referers = append(referers, src.BaseURL+"/")
	}
	referers = append(referers, "")
	// Dedupe referers.
	seenRef := map[string]bool{}
	var refs []string
	for _, r := range referers {
		if !seenRef[r] {
			seenRef[r] = true
			refs = append(refs, r)
		}
	}

	var lastErr error
	for _, cand := range candidates {
		u, err := sources.IsSafeExternalURL(cand)
		if err != nil {
			lastErr = err
			continue
		}
		if rem, prev := m.imageCooldownRemaining(u.String()); rem > 0 {
			lastErr = fmt.Errorf("%w: 冷卻中（剩 %s）: %s", errPermanentImage, rem.Round(time.Second), prev)
			continue
		}
		candPermanent := false
		candForbidden := false
		for ri, ref := range refs {
			for attempt := 0; attempt < 3; attempt++ {
				data, ct, status, wait, ferr := m.fetchImageOnce(ctx, u.String(), sourceID, ref)
				if ferr == nil {
					return data, ct, nil
				}
				if errors.Is(ferr, errIgnoredImage) {
					return nil, "", errIgnoredImage
				}
				lastErr = ferr
				if isPermanentImageStatus(status) || errors.Is(ferr, errPermanentImage) {
					candPermanent = true
					break // referer changes cannot fix a permanent error
				}
				if status == http.StatusForbidden {
					candForbidden = true
				}
				transient := status == 403 || status == 429 || status >= 500 || status == 0
				if !transient {
					break
				}
				// 403: try next referer quickly; 429/5xx: backoff.
				if status == 403 && ri < len(refs)-1 {
					break
				}
				if attempt == 2 {
					break
				}
				backoff := wait
				if backoff <= 0 {
					backoff = time.Duration(1<<attempt) * time.Second
				}
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
				backoff += time.Duration(rand.Intn(500)) * time.Millisecond
				select {
				case <-ctx.Done():
					return nil, "", ctx.Err()
				case <-time.After(backoff):
				}
			}
			if candPermanent {
				break
			}
		}
		if candPermanent {
			m.recordImageCooldown(u.String(), permanentImageCooldown, lastErr)
		} else if candForbidden {
			m.recordImageCooldown(u.String(), forbiddenImageCooldown, lastErr)
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("沒有可用的圖片 URL")
	}
	return nil, "", lastErr
}

func (m *Manager) fetchImageOnce(ctx context.Context, targetURL string, sourceID int64, referer string) ([]byte, string, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", 0, 0, err
	}
	var prefs map[string]any
	if m.srcMgr != nil {
		prefs = m.srcMgr.GetPrefs(sourceID)
	}
	ua, _ := prefs["_userAgent"].(string)
	if ua == "" {
		ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif,*/*;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if ck, ok := prefs["_cookie"].(string); ok && ck != "" && m.srcMgr != nil {
		if src, ok := m.srcMgr.GetSource(sourceID); ok && sources.SameDomain(src.BaseURL, targetURL) {
			req.Header.Set("Cookie", ck)
		}
	}
	resp, err := sources.FetchMedia(req)
	if err != nil {
		return nil, "", 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", resp.StatusCode, retryAfter(resp), fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", 0, 0, err
	}
	if len(b) > maxImageBytes {
		return nil, "", resp.StatusCode, 0, fmt.Errorf("%w: 圖片超過 %d MiB 上限", errPermanentImage, maxImageBytes>>20)
	}
	if resp.ContentLength > 0 && int64(len(b)) != resp.ContentLength {
		return nil, "", 0, 0, fmt.Errorf("圖片截斷：Content-Length %d 實際 %d", resp.ContentLength, len(b))
	}
	ct, err := validateImageBytes(b)
	if err != nil {
		return nil, "", resp.StatusCode, 0, err
	}
	return b, ct, resp.StatusCode, 0, nil
}
