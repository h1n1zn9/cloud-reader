package sources

import (
	"strings"
	"testing"
)

func TestLazyIllustrations(t *testing.T) {
	for _, raw := range []string{`<img class="lazy" src="data:image/gif;base64,R0lGODlh..." data-src="https://cdn.example.com/01.jpg" alt="彩頁">`, `<img src="/static/loading.gif" data-original="https://cdn.example.com/real.jpg">`, `<img srcset="//cdn.example.com/01.jpg 1x, b.jpg 2x">`} {
		got := RewriteNovelHTML(raw, 1, "https://book.example/ch", "")
		if !strings.Contains(got, "/api/img-proxy?url=https%3A%2F%2Fcdn.example.com") || strings.Contains(got, "loading") || strings.Contains(got, "data-") || RewriteNovelHTML(got, 1, "", "") != got {
			t.Fatal(got)
		}
	}
	if got := RewriteNovelHTML(`a<img src="data:image/gif;base64,x" alt="junk">b`, 1, "", ""); got != "ab" {
		t.Fatal(got)
	}
}
