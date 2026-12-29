package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFreeOnly(t *testing.T) {
	text := "<p>" + strings.Repeat("economy ", 60) + "</p>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"isAccessibleForFree":%t}</script></head><body><article>%s</article></body></html>`, r.URL.Path == "/free", text)
	}))
	defer srv.Close()
	f := NewFetcher(true)
	for _, c := range []struct {
		path           string
		freeOnly, kept bool
	}{{"/free", true, true}, {"/paid", true, false}, {"/broken", true, false}, {"/paid", false, true}, {"/broken", false, true}} {
		s := Story{Title: "T", URL: srv.URL + c.path, FeedHTML: text, FreeOnly: c.freeOnly}
		if _, err := f.Article(context.Background(), s, 50); (err == nil) != c.kept {
			t.Errorf("%s with FreeOnly=%t: kept should be %t, got %v", c.path, c.freeOnly, c.kept, err)
		}
	}
}
