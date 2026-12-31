package sources

import (
	"net"
	"strings"
	"testing"
)

func TestPublicMedia(t *testing.T) {
	for _, addr := range []string{
		"100.64.0.0", "100.127.255.255", "198.18.0.1", "198.19.255.254",
		"192.0.0.1", "192.0.0.254", "64:ff9b::1", "2002:0808:0808::1", "2001::1", "64:ff9b:1::1", "::1", "::ffff:192.168.1.1",
		"224.0.0.1", "169.254.169.254",
	} {
		if SafeIP(net.ParseIP(addr)) {
			t.Errorf("SafeIP(%s) should be false", addr)
		}
	}
	if !SafeIP(net.ParseIP("8.8.8.8")) || SameDomain("https://a.co.uk", "https://b.co.uk") {
		t.Fatal("domain or IP classification")
	}
	for _, badURL := range []string{
		"http://localhost/index.json",
		"http://sub.localhost/index.json",
		"http://127.0.0.1/index.json",
		"http://198.18.0.1/index.json",
		"http://[64:ff9b::1]/index.json",
		"http://0.0.0.0/index.json",
		"ftp://example.com/index.json",
	} {
		if _, err := IsSafeExternalURL(badURL); err == nil {
			t.Errorf("IsSafeExternalURL(%q) should fail", badURL)
		}
	}
	mgr, err := NewManager(t.TempDir(), "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.ShutdownRunner()
	if err := mgr.SetRepoURLs([]string{"http://127.0.0.1:8080/evil.json"}); err == nil {
		t.Fatal("SetRepoURLs must reject loopback URL")
	}
	if err := mgr.SetRepoURLs([]string{"http://198.18.0.5/evil.json"}); err == nil {
		t.Fatal("SetRepoURLs must reject benchmark IP URL")
	}
}

func TestNovelFilter(t *testing.T) {
	got := RewriteNovelHTML(`<p onclick="bad()">正文<img onerror="bad()" src="a.jpg"><img src="data:image/png;base64,abc"><img src="/api/backup/download"><a href="jav&#97;script:bad()">x</a><iframe>bad</iframe></p>`, 1, "https://example.org/ch", "")
	if strings.Contains(got, "bad") || strings.Contains(got, "data:") || strings.Contains(got, "/api/backup/download") || !strings.Contains(got, "正文") || !strings.Contains(got, "/api/img-proxy") {
		t.Fatal(got)
	}
}
