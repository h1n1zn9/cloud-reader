package server

import (
	"archive/zip"
	"cloud-reader/internal/library"
	"cloud-reader/internal/ops"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func p2Request(h http.Handler, method, path, body, site, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if site != "" {
		r.Header.Set("Sec-Fetch-Site", site)
	}
	if token != "" {
		r.AddCookie(&http.Cookie{Name: "cr_session", Value: token})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestBackupRestoreLimit(t *testing.T) {
	s, h := newSecurityTestServer(t, "", "")
	s.ops = ops.NewManager(s.cfg, nil)
	w := p2Request(h, "POST", "/api/backup/restore", strings.Repeat(" ", ops.MaxBackupBytes+1), "", "")
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatal(w.Code, w.Body)
	}
}

func TestSessionLifecycle(t *testing.T) {
	s, h := newSecurityTestServer(t, "secret", "")
	login := func() string {
		w := p2Request(h, "POST", "/api/auth/login", `{"password":"secret"}`, "", "")
		for _, c := range w.Result().Cookies() {
			if c.Name == "cr_session" {
				return c.Value
			}
		}
		t.Fatalf("login failed %v", w.Code)
		return ""
	}
	check := func(token string, status int) {
		if w := p2Request(h, "GET", "/api/profile", "", "", token); w.Code != status {
			t.Fatalf("profile %d want %d", w.Code, status)
		}
	}
	old := login()
	other := login()
	if w := p2Request(h, "POST", "/api/auth/logout", "", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	check(other, 200)
	check(old, 200)
	check(s.signSession(time.Now().Unix()-1, 0), 401)
	check(old+"0", 401)
	if w := p2Request(h, "POST", "/api/auth/logout", "", "", old); w.Code != 200 {
		t.Fatal(w.Code)
	}
	check(old, 401)
	check(other, 200)
	check(login(), 200)
}
func TestReadRequestSecurity(t *testing.T) {
	_, h := newSecurityTestServer(t, "", "")
	for _, method := range []string{"GET", "HEAD"} {
		w := p2Request(h, method, "/api/sources/action?mode=latest", "", "cross-site", "")
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
		for k, v := range map[string]string{"Referrer-Policy": "same-origin", "X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "object-src 'none'; base-uri 'self'; frame-ancestors 'none'"} {
			if w.Header().Get(k) != v {
				t.Error(k)
			}
		}
	}
	for _, site := range []string{"", "same-site", "same-origin", "none"} {
		if w := p2Request(h, "GET", "/api/sources/1/browse?mode=arbitrary", "", site, ""); w.Code != 400 || !strings.Contains(w.Body.String(), "invalid browse mode") {
			t.Fatal(site, w.Code, w.Body)
		}
	}
}
func TestSwitchLimits(t *testing.T) {
	s, h := newSecurityTestServer(t, "", "")
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: "cr_uid", Value: "legacy"})
	if s.ensureUserID(httptest.NewRecorder(), r) != "legacy" || len(generateUserID()) != 32 {
		t.Fatal("ID compatibility")
	}
	for i := 0; i < 11; i++ {
		id, want := strings.Repeat("a", 64), 200
		if i == 0 {
			id = "legacy"
			want = 400
		}
		if i == 10 {
			want = 429
		}
		w := p2Request(h, "POST", "/api/profile/switch", `{"userId":"`+id+`"}`, "", "")
		if w.Code != want {
			t.Fatalf("attempt %d: %d", i+1, w.Code)
		}
	}
}
func TestEPUBAssetHeaders(t *testing.T) {
	s, _ := newSecurityTestServer(t, "", "")
	f, err := os.CreateTemp(t.TempDir(), "*.epub")
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	names := []string{"page.html", "image.svg"}
	for _, name := range names {
		entry, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		entry.Write([]byte("<script/>"))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	defer s.zipCache.CloseAll()
	for _, name := range names {
		w := httptest.NewRecorder()
		s.serveEPUBAsset(w, httptest.NewRequest("GET", "/", nil), library.Book{ID: "test", Source: "local", SourceID: f.Name(), Format: "epub"}, name)
		if w.Code != 200 || w.Header().Get("Content-Disposition") != "attachment" || w.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal(name, w.Code, w.Header())
		}
	}
}
