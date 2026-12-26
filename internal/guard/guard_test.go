package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanBlocksUnsafeURLsAndAllowsReaderAssets(t *testing.T) {
	in := `<p>` +
		`<img src="//evil.com/x.png">` +
		`<img src="data:image/svg+xml,<svg/>">` +
		`<img src="/api/backup/download">` +
		`<img src="/api/books/abc/epub-asset/../../secret">` +
		`<img src="/api/img-proxy?url=https%3A%2F%2Fexample.org%2Fa.jpg">` +
		`<img src="/api/books/book_1/epub-asset/OEBPS/Images/i1.jpg">` +
		`<img src="/api/books/book_1/md-asset/images/i2.png">` +
		`<a href="javascript:alert(1)">js</a>` +
		`<a href="//evil.com">proto</a>` +
		`<a href="#ch2">anchor</a>` +
		`<svg><image href="/api/backup/download"/><image href="/api/books/book_1/epub-asset/Images/c.jpg"/></svg>` +
		`</p>`
	got := Clean(in)
	for _, bad := range []string{"evil.com", "data:", "javascript:", "/api/backup/download", "../../secret"} {
		if strings.Contains(got, bad) {
			t.Errorf("Clean leaked %q in %s", bad, got)
		}
	}
	for _, good := range []string{
		`/api/img-proxy?url=`,
		`/api/books/book_1/epub-asset/OEBPS/Images/i1.jpg`,
		`/api/books/book_1/md-asset/images/i2.png`,
		`href="#ch2"`,
		`/api/books/book_1/epub-asset/Images/c.jpg`,
	} {
		if !strings.Contains(got, good) {
			t.Errorf("Clean dropped safe URL %q in %s", good, got)
		}
	}
}

func TestWriteJSONCreatesParentAndWritesAtomically(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nested", "data.json")
	if err := WriteJSON(p, map[string]any{"ok": true, "n": 3}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("unexpected content: %s", b)
	}
}
