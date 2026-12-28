package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type catalogTransport map[string]string

func (r catalogTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, ok := r[req.URL.String()]
	status := 200
	if !ok {
		status = 503
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {r["type"]}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestRefreshPreservesUnavailableRepos(t *testing.T) {
	const a, b = "https://example.org/a", "https://example.org/b"
	item := func(id int64, name string) string {
		data, err := json.Marshal([]SourceMeta{{ID: id, Name: name, SourceCodeLanguage: 1, SourceCodeURL: a}})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	r := catalogTransport{a: item(11, "old"), b: item(12, "keep")}
	m := &Manager{dataDir: t.TempDir(), repoURLs: []string{a, b}, httpClient: &http.Client{Transport: r}}
	refresh := func() {
		t.Helper()
		if _, err := m.RefreshCatalog(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	r[a] = item(13, "new")
	delete(r, b)
	refresh()
	r[b] = "[]"
	refresh()
	r[b] = item(14, "oversize") + strings.Repeat(" ", maxCatalogBytes)
	refresh()
	if m.sourceMap[12].Name != "keep" || m.sourceMap[13].Name != "new" || m.sourceMap[11].Name != "" || m.sourceMap[14].Name != "" {
		t.Fatal("wrong merged catalog")
	}
	disk := func() []byte {
		data, err := os.ReadFile(filepath.Join(m.dataDir, "sources_catalog.json"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := disk()
	r[a] = "[]"
	r[b] = "[]"
	if _, err := m.RefreshCatalog(context.Background()); err == nil || !bytes.Equal(before, disk()) || m.sourceMap[12].Name != "keep" {
		t.Fatal("empty refresh replaced catalog")
	}
}

func TestRejectInvalidPluginCache(t *testing.T) {
	const url = "https://example.org/code"
	for _, r := range []catalogTransport{{url: strings.Repeat("x", maxPluginCodeBytes+1)}, {url: "error", "type": "text/html; charset=utf-8"}, {url: "<html>failure</html>"}} {
		m := &Manager{dataDir: t.TempDir(), httpClient: &http.Client{Transport: r}}
		if _, err := m.getPluginCode(context.Background(), SourceMeta{ID: 42, Version: "1", SourceCodeURL: url}, false); err == nil {
			t.Error("accepted invalid plugin")
		}
		if _, err := os.Stat(filepath.Join(m.dataDir, "plugins", "42_1.js")); !os.IsNotExist(err) {
			t.Error("invalid plugin cached")
		}
	}
}
