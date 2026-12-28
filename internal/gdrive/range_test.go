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

type partialResponse struct{ header, body string }

func (r partialResponse) RoundTrip(*http.Request) (*http.Response, error) {
	h := http.Header{}
	if r.header != "" {
		h.Set("Content-Range", r.header)
	}
	return &http.Response{StatusCode: 206, Header: h, Body: io.NopCloser(strings.NewReader(r.body))}, nil
}
func TestFetchRangeValidation(t *testing.T) {
	c := NewClient(&TokenProvider{accessToken: "token", expiry: time.Now().Add(time.Hour)})
	for _, tc := range []struct {
		header, body string
		valid        bool
	}{
		{"bytes 2-4/6", "cde", true}, {"bytes 2-3/4", "cd", true},
		{"bytes 1-3/6", "bcd", false}, {"", "cde", false}, {"bytes 2-4/6", "cd", false},
		{"bytes 2-4/6", "cdef", false}, {"bytes 2-3/6", "cd", false}, {"bytes 2-4/4", "cde", false}, {"bytes 2-4/*", "cde", false},
	} {
		c.httpClient = &http.Client{Transport: partialResponse{tc.header, tc.body}}
		got, err := c.FetchRange(context.Background(), "file", 2, 4)
		if (err == nil) != tc.valid || (tc.valid && string(got) != tc.body) || (!tc.valid && got != nil) {
			t.Errorf("%+v: got %q, %v", tc, got, err)
		}
	}
}
