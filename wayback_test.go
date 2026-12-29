package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(q *http.Request) (*http.Response, error) { return r(q) }

// TestWaybackCopy uses the archive's real host names, because the checks for
// archived pages go by host and a local test server never reaches them.
func TestWaybackCopy(t *testing.T) {
	const snap = "/web/20150702030405id_/"
	page := func(word string, n int) string {
		// article-container is also a class archive.today uses for its own frame.
		return `<html><body><div class="article-container"><article><p>` + strings.Repeat(word+" words in this test story, enough to count. ", n) + `</p></article></div></body></html>`
	}
	f := NewFetcher(true)
	f.client = &http.Client{Transport: roundTrip(func(q *http.Request) (*http.Response, error) {
		code, ctype, body := 200, "text/html", ""
		switch {
		case q.URL.Host == "archive.org":
			ctype = "application/json"
			body = `{"archived_snapshots":{"closest":{"available":true,"url":"http://web.archive.org/web/20150702030405/` + q.URL.Query().Get("url") + `","timestamp":"20150702030405","status":"200"}}}`
		case q.URL.Host == "web.archive.org" && strings.HasPrefix(q.URL.Path, snap):
			n := 60
			if strings.HasSuffix(q.URL.Path, "/stub") {
				n = 2
			}
			body = page("Saved", n)
		case q.URL.Path == "/edited":
			body = page("Edited", 60)
		default:
			code = 404
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {ctype}}, Body: io.NopCloser(strings.NewReader(body)), Request: q}, nil
	})}
	f.preferArchived = true
	for path, want := range map[string]bool{"/removed": true, "/edited": true, "/stub": false} {
		a, err := f.Article(context.Background(), Story{Title: "t", URL: "https://example.com" + path, Published: time.Now()}, 100)
		if want && (err != nil || !strings.Contains(a.Body, "Saved words") || a.Archived.IsZero()) {
			t.Errorf("%s: want the archived copy, got %v, %d words, archived %v", path, err, a.Words, a.Archived)
		}
		if !want && err == nil {
			t.Errorf("%s: a copy with too little text was kept", path)
		}
	}
}
