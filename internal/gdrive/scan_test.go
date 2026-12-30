package gdrive

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type scanTransport func(*http.Request) string

func (fn scanTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fn(req)))}, nil
}

func TestDriveBatchAndChanges(t *testing.T) {
	c := NewClient(&TokenProvider{accessToken: "token", expiry: time.Now().Add(time.Hour)})
	calls := 0
	c.httpClient.Transport = scanTransport(func(req *http.Request) string {
		calls++
		q := req.URL.Query()
		if q.Get("supportsAllDrives") != "true" {
			t.Fatal(q)
		}
		if req.URL.Path != "/drive/v3/changes/startPageToken" && q.Get("includeItemsFromAllDrives") != "true" {
			t.Fatal(q)
		}
		switch req.URL.Path {
		case "/drive/v3/files":
			if q.Get("pageSize") != "1000" || q.Get("q") != `('a' in parents or 'b\\c\'d' in parents) and trashed = false` || !strings.Contains(q.Get("fields"), "parents") {
				t.Fatal(q)
			}
			if q.Get("pageToken") == "next" {
				return `{"files":[{"id":"two","parents":["a"]}]}`
			}
			return `{"nextPageToken":"next","files":[{"id":"one","parents":["a","other"]}]}`
		case "/drive/v3/changes/startPageToken":
			return `{"startPageToken":"start"}`
		case "/drive/v3/changes":
			if q.Get("pageToken") == "start" {
				return `{"changes":[{"fileId":"a","removed":true}],"nextPageToken":"second"}`
			}
			return `{"changes":[{"fileId":"b","file":{"parents":["a"]}}],"newStartPageToken":"end"}`
		}
		t.Fatal(req.URL)
		return ""
	})
	if out, err := c.ListChildrenBatch(t.Context(), nil); len(out) != 0 || err != nil || calls != 0 {
		t.Fatal(out, err)
	}
	out, err := c.ListChildrenBatch(t.Context(), []string{"a", `b\c'd`})
	if err != nil || len(out) != 2 || len(out["a"]) != 2 || calls != 2 {
		t.Fatal(out, err)
	}
	start, err := c.GetStartPageToken(t.Context())
	if err != nil || start != "start" {
		t.Fatal(start, err)
	}
	changes, end, truncated, err := c.ListChanges(t.Context(), start, 2)
	if err != nil || truncated || end != "end" || len(changes) != 2 || !changes[0].Removed || changes[1].File.Parents[0] != "a" {
		t.Fatal(changes, end, err)
	}
	before := calls
	_, _, truncated, err = c.ListChanges(t.Context(), start, 0)
	if !truncated || err != nil || calls != before+1 {
		t.Fatal(truncated, err, calls)
	}
}
