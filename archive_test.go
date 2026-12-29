package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestArchive(t *testing.T) {
	text := func(w string) string {
		return "<html><body><article><p>" + strings.Repeat(w+" words in this test story, enough to count. ", 60) + `</p><p><a href="/other">link</a></p></article></body></html>`
	}
	looked := map[string]string{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lookup" {
			u := r.URL.Query().Get("url")
			looked[strings.TrimPrefix(u, srv.URL)] = r.URL.Query().Get("timestamp")
			if strings.HasSuffix(u, "/nocopy") {
				fmt.Fprint(w, `{"archived_snapshots":{}}`)
				return
			}
			fmt.Fprintf(w, `{"archived_snapshots":{"closest":{"available":true,"url":"%s/web/20150702030405/%s","timestamp":"20150702030405","status":"200"}}}`, srv.URL, u)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		switch {
		case strings.HasPrefix(r.URL.Path, "/web/20150702030405id_/"):
			fmt.Fprint(w, text("Saved"))
		case r.URL.Path == "/live", r.URL.Path == "/nocopy":
			fmt.Fprint(w, text("Edited"))
		case r.URL.Path == "/paid":
			fmt.Fprint(w, `<script type="application/ld+json">{"isAccessibleForFree":false}</script>`+text("Teaser"))
		case r.URL.Path == "/refused":
			w.WriteHeader(403)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	f := NewFetcher(true)
	f.wayback = srv.URL + "/lookup"
	when := time.Date(2015, 6, 30, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		path   string
		prefer bool
		want   string // first word of the text, or "" for an error
		lookup bool
	}{
		{"/removed", false, "Saved", true},
		{"/live", false, "Edited", false},
		{"/live", true, "Saved", true},
		{"/nocopy", true, "Edited", true},
		{"/paid", true, "Teaser", false},
		{"/refused", true, "", false},
	} {
		clear(looked)
		f.preferArchived = c.prefer
		a, err := f.Article(context.Background(), Story{Title: "t", URL: srv.URL + c.path, Published: when}, 100)
		got := ""
		if err == nil {
			got = strings.Fields(tagRE.ReplaceAllString(a.Body, " "))[0]
		}
		if stamp, did := looked[c.path]; got != c.want || did != c.lookup || did && stamp != "20150630000000" {
			t.Errorf("%s prefer=%v: got %q (%v), lookups %v", c.path, c.prefer, got, err, looked)
		}
		if a.Archived.IsZero() == (c.want == "Saved") {
			t.Errorf("%s: archived date %v", c.path, a.Archived)
		}
		if c.want == "Saved" && !strings.Contains(a.Body, srv.URL+"/other") {
			t.Errorf("%s: link points at the archive: %s", c.path, a.Body[len(a.Body)-120:])
		}
	}
	clear(looked)
	a, err := f.Article(context.Background(), Story{Title: "t", URL: srv.URL + "/removed", Wanted: when}, 100)
	if err != nil || looked["/removed"] != "20150630000000" {
		t.Errorf("listed link: %v %v", err, looked)
	}
	if p := articlePage(a, time.UTC); strings.Contains(p, "June 30") || !strings.Contains(p, "archived copy from July 2, 2015") {
		t.Errorf("a listed link's date is not a publication date:\n%.600s", p)
	}
	if _, err := f.Article(context.Background(), Story{Title: "t", URL: srv.URL + "/gone"}, 100); err != nil || looked["/gone"] != "19960101" {
		t.Errorf("undated story should use the oldest copy: %v %v", err, looked)
	}
}

func TestArchivedURL(t *testing.T) {
	for _, c := range []struct {
		url  string
		want bool
	}{
		{"https://archive.ph/2026-12-30/abc123def", true},             // real snapshot
		{"https://archive.ph/abc123DEF", true},                        // bare id snapshot
		{"https://archive.ph/submit/?url=https%3A%2F%2Fx.com", false}, // the form echoing its target: not a copy
		{"https://archive.ph/newest/https://x.com/a", false},          // lookup redirect page, not a copy yet
		{"https://archive.ph/?url=x", false},                          // homepage/search
		{"https://www.nytimes.com/2026/12/29/business/x.html", false}, // original site
		{"https://web.archive.org/web/20261229/x", false},             // Wayback is not archive.today
	} {
		if got := archivedURL(c.url); got != c.want {
			t.Errorf("archivedURL(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}
