package sources

import (
	"net"
	"strings"
	"testing"
)

func TestPublicMedia(t *testing.T) {
	for _, addr := range []string{"100.64.0.0", "100.127.255.255", "::1", "::ffff:192.168.1.1", "224.0.0.1", "169.254.169.254"} {
		if SafeIP(net.ParseIP(addr)) {
			t.Error(addr)
		}
	}
	if !SafeIP(net.ParseIP("8.8.8.8")) || SameDomain("https://a.co.uk", "https://b.co.uk") {
		t.Fatal("domain or IP classification")
	}
}

func TestNovelFilter(t *testing.T) {
	got := RewriteNovelHTML(`<p onclick="bad()">正文<img onerror="bad()" src="a.jpg"><a href="jav&#97;script:bad()">x</a><iframe>bad</iframe></p>`, 1, "https://example.org/ch", "")
	if strings.Contains(got, "bad") || !strings.Contains(got, "正文") || !strings.Contains(got, "/api/img-proxy") {
		t.Fatal(got)
	}
}
