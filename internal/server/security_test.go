package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cloud-reader/internal/config"
	"cloud-reader/internal/library"
	"cloud-reader/internal/pcqueue"
	"cloud-reader/internal/sources"
)

func newSecurityTestServer(t *testing.T, pw, workerSecret string) (*Server, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	store, err := library.NewStore(dir, dir+"/cache", 32)
	if err != nil {
		t.Fatal(err)
	}
	srcMgr, err := sources.NewManager(dir, "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srcMgr.ShutdownRunner)
	cfg := &config.Config{
		DataDir:        dir,
		CacheDir:       dir + "/cache",
		AppTitle:       "Test",
		AppPassword:    pw,
		PCWorkerSecret: workerSecret,
	}
	s := New(cfg, nil, store, srcMgr, nil)
	s.SetPCQueue(pcqueue.NewManager(dir))
	t.Cleanup(s.Close)
	return s, s.Handler()
}

func TestCSRFProtectionAndSecureCookie(t *testing.T) {
	_, h := newSecurityTestServer(t, "", "wk-secret")

	// Cross-site Sec-Fetch-Site must be blocked
	req := httptest.NewRequest(http.MethodPost, "https://reader.example.com/api/favorites", bytes.NewBufferString(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site Sec-Fetch-Site expected 403, got %d", rec.Code)
	}

	// Mismatched Origin must be blocked
	req = httptest.NewRequest(http.MethodPost, "https://reader.example.com/api/scan", nil)
	req.Header.Set("Origin", "https://evil.example.org")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("mismatched Origin expected 403, got %d", rec.Code)
	}

	// Origin: null must be blocked
	req = httptest.NewRequest(http.MethodDelete, "https://reader.example.com/api/favorites?key=a", nil)
	req.Header.Set("Origin", "null")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Origin null expected 403, got %d", rec.Code)
	}

	// Form POST without JSON Content-Type / X-Requested-With on JSON endpoint must be blocked
	req = httptest.NewRequest(http.MethodPost, "https://reader.example.com/api/categories", bytes.NewBufferString("categories=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://reader.example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("non-JSON POST expected 415, got %d", rec.Code)
	}

	// Same-origin JSON POST succeeds and sets Secure flag on cr_uid under HTTPS
	req = httptest.NewRequest(http.MethodPost, "http://reader.example.com/api/categories", bytes.NewBufferString(`{"categories":["追更中"]}`))
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Origin", "https://reader.example.com")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin HTTPS JSON POST expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var uidCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "cr_uid" {
			uidCookie = c
		}
	}
	if uidCookie == nil || !uidCookie.Secure {
		t.Fatalf("expected Secure cr_uid cookie on HTTPS, got %+v", uidCookie)
	}
}

func TestPCQueueShortcutBlocksCookieOnlyGETCSRF(t *testing.T) {
	s, h := newSecurityTestServer(t, "pw123", "wk-secret")
	sessionCookie := &http.Cookie{Name: "cr_session", Value: s.authToken()}

	// Unauthenticated GET -> 401
	req := httptest.NewRequest(http.MethodGet, "https://reader.example.com/api/pc-queue/shortcut?url=https://example.org/1", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET expected 401, got %d", rec.Code)
	}

	// Cookie-only GET -> 405 Method Not Allowed (CSRF blocked)
	req = httptest.NewRequest(http.MethodGet, "https://reader.example.com/api/pc-queue/shortcut?url=https://example.org/1", nil)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("cookie-only GET expected 405, got %d", rec.Code)
	}

	// Query credentials must never authorize a shortcut.
	req = httptest.NewRequest(http.MethodGet, "https://reader.example.com/api/pc-queue/shortcut?url=https://example.org/1&secret=wk-secret", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("query secret: %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/pc-queue/shortcut?url=https://example.org/1", nil)
	req.Header.Set("X-Worker-Secret", "wk-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("worker-secret GET expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Same-origin cookie POST -> 200
	req = httptest.NewRequest(http.MethodPost, "https://reader.example.com/api/pc-queue/shortcut", bytes.NewBufferString(`{"url":"https://example.org/2"}`))
	req.AddCookie(sessionCookie)
	req.Header.Set("Origin", "https://reader.example.com")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie POST expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestLoginRateLimiterEvictsAndHandlesMalformedAddr(t *testing.T) {
	s, h := newSecurityTestServer(t, "correct-pw", "wk-secret")

	// Pre-fill 4096 active failure entries
	now := time.Now()
	s.loginMu.Lock()
	for i := 0; i < 4096; i++ {
		s.failures[fmt.Sprintf("10.0.%d.%d", i/256, i%256)] = loginEntry{
			count:    1,
			resetAt:  now.Add(time.Minute),
			lastSeen: now.Add(-time.Duration(4096-i) * time.Millisecond),
		}
	}
	s.loginMu.Unlock()

	// New IP with malformed RemoteAddr (no port) must STILL be rate-limited after 8 failures
	for i := 0; i < 8; i++ {
		req := httptest.NewRequest(http.MethodPost, "https://reader.example.com/api/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.RemoteAddr = "203.0.113.55"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "https://reader.example.com/api/auth/login", strings.NewReader(`{"password":"wrong"}`))
	req.RemoteAddr = "203.0.113.55"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("9th attempt from new IP after 4096 entries expected 429, got %d", rec.Code)
	}
}

func TestFunnelAuth(t *testing.T) {
	for _, tc := range []struct {
		funnel bool
		pw     string
	}{{true, ""}, {true, "  "}, {true, "pw"}, {false, ""}} {
		t.Run(fmt.Sprintf("%t-%q", tc.funnel, tc.pw), func(t *testing.T) {
			s, h := newSecurityTestServer(t, tc.pw, "")
			s.cfg.TSFunnel = tc.funnel
			req := httptest.NewRequest("GET", "/api/pc-queue/list", nil)
			if s.isAuthed(req) == tc.funnel {
				t.Fatal("unexpected anonymous access")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if !tc.funnel {
				if rec.Code != 200 {
					t.Fatal(rec.Code)
				}
				return
			}
			if rec.Code != 401 {
				t.Fatal(rec.Code)
			}
			for _, path := range []string{"/api/auth/status", "/api/bootstrap"} {
				rec = httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
				if !strings.Contains(rec.Body.String(), `"passwordRequired":true`) {
					t.Fatal(path, rec.Body.String())
				}
			}
			login := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(fmt.Sprintf(`{"password":%q}`, tc.pw)))
			login.Header.Set("Content-Type", "application/json")
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, login)
			if strings.TrimSpace(tc.pw) == "" {
				if rec.Code != 403 || len(rec.Result().Cookies()) != 0 {
					t.Fatal(rec.Code, rec.Header())
				}
				return
			}
			if rec.Code != 200 {
				t.Fatal(rec.Code)
			}
			for _, c := range rec.Result().Cookies() {
				req.AddCookie(c)
			}
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Fatal(rec.Code)
			}
		})
	}
}

func TestWorkerRateLimit(t *testing.T) {
	_, h := newSecurityTestServer(t, "pw", "worker")
	for i := 1; i <= 10; i++ {
		req := httptest.NewRequest("GET", "/api/pc-queue/list", nil)
		if i%2 == 0 && i < 10 {
			req = httptest.NewRequest("POST", "/api/pc-queue/claim", nil)
		}
		req.RemoteAddr = "192.0.2.1"
		req.Header.Set("X-Worker-Secret", "wrong")
		want := 401
		if i == 9 {
			want = 429
		}
		if i == 10 {
			req.RemoteAddr = "192.0.2.2"
			req.Header.Del("X-Worker-Secret")
			req.Header.Set("Authorization", "Bearer worker")
			want = 200
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("attempt %d: got %d want %d", i, rec.Code, want)
		}
	}
}
