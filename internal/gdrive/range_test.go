package gdrive

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type ignoredRange struct{}

func (ignoredRange) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("abcdef"))}, nil
}

func TestIgnoredRange(t *testing.T) {
	c := NewClient(&TokenProvider{accessToken: "token", expiry: time.Now().Add(time.Hour)})
	c.httpClient = &http.Client{Transport: ignoredRange{}}
	if _, err := c.FetchRange(context.Background(), "file", 2, 3); err == nil {
		t.Fatal("accepted wrong offset")
	}
	data, err := c.FetchRange(context.Background(), "file", 0, 1)
	if err != nil || string(data) != "ab" {
		t.Fatalf("got %q, %v", data, err)
	}
}
