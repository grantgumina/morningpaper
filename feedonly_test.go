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

func TestFeedOnly(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/feed" {
			t.Errorf("requested %s, want only the feed", r.URL.Path)
			return
		}
		fmt.Fprintf(w, `<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>
<item><title>Long</title><link>%[1]s/long</link><content:encoded><![CDATA[<p>%[2]s</p><img src="%[1]s/pic.jpg">]]></content:encoded></item>
<item><title>Short</title><link>%[1]s/short</link><content:encoded><![CDATA[<p>brief</p>]]></content:encoded></item></channel></rss>`, srv.URL, strings.Repeat("storage ", 60))
	}))
	defer srv.Close()
	f := NewFetcher(true)
	f.pictures, f.preferArchived, f.wayback = true, true, srv.URL+"/wayback"
	st, err := f.Feed(context.Background(), "Storage", Feed{Name: "F", URL: srv.URL + "/feed", FeedOnly: true}, time.Time{})
	if err != nil || len(st) != 2 {
		t.Fatal(st, err)
	}
	a, err := f.Article(context.Background(), st[0], 50)
	if err != nil || a.Words != 60 || a.LeftOut != 1 {
		t.Errorf("got %d words, %d left out, %v", a.Words, a.LeftOut, err)
	}
	if err := wellFormed(articlePage(a, time.UTC)); err != nil {
		t.Error(err)
	}
	if _, err := f.Article(context.Background(), st[1], 50); err == nil {
		t.Error("a short story was kept")
	}
}
