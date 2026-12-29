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

func TestFavoritesFirst(t *testing.T) {
	text := "<p>" + strings.Repeat("word ", 60) + "</p>"
	story := func(source string, n int, fav bool) Story {
		return Story{Section: source, Source: source, Title: fmt.Sprintf("%s%d", source, n), URL: fmt.Sprintf("https://example.com/%s%d", source, n), FeedHTML: text, FeedOnly: true, Favorite: fav}
	}
	short := story("B", 0, true)
	short.FeedHTML = "<p>brief</p>"
	qs := func() [][]Story {
		return [][]Story{
			{story("A", 1, false), story("A", 2, false), story("A", 3, false)},
			{short, story("B", 1, true), story("C", 1, true), story("B", 2, true), story("B", 3, true), story("D", 1, false)},
		}
	}
	for _, c := range []struct {
		articles, perDay int
		want             string
	}{
		{6, 2, "A1 A2 B1 C1 B2 D1"},
		{10, 2, "A1 A2 A3 B1 C1 B2 D1"}, // B3 waits for another day
		{2, 2, "B1 C1"},                 // each favorite gets one before any gets two
		{10, 0, "A1 A2 A3 D1"},
	} {
		var got []string
		for _, a := range collect(context.Background(), NewFetcher(true), Config{Articles: c.articles, FavoritesPerDay: c.perDay, MinWords: 50}, qs()) {
			got = append(got, a.Title)
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%d articles, %d per favorite: got %s, want %s", c.articles, c.perDay, s, c.want)
		}
	}
}

func TestFeedFilters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		item := func(title, extra string) string {
			return "<item><title>" + title + "</title><link>https://example.com/" + title[:3] + "</link>" + extra + "</item>"
		}
		fmt.Fprint(w, `<rss version="2.0"><channel>`+
			item("Essay", `<category>Articles</category><enclosure url="https://example.com/a.jpg" type="image/jpeg"/>`)+
			item("Vfyw: a window", `<category>Articles</category>`)+
			item("Episode", `<category>Articles</category><enclosure url="https://example.com/a.mp3" type="audio/mpeg"/>`)+
			item("Update", `<category>Daily Update</category>`)+`</channel></rss>`)
	}))
	defer srv.Close()
	feed := Feed{Name: "F", URL: srv.URL, OnlyCategories: []string{"Articles"}, SkipTitles: []string{"VFYW"}, SkipAudio: true, Favorite: true}
	st, err := NewFetcher(true).Feed(context.Background(), "S", feed, time.Time{})
	if err != nil || len(st) != 1 || st[0].Title != "Essay" || !st[0].Favorite {
		t.Errorf("got %+v, %v", st, err)
	}
	if st, _ = NewFetcher(true).Feed(context.Background(), "S", Feed{Name: "F", URL: srv.URL}, time.Time{}); len(st) != 4 {
		t.Errorf("without filters: got %d stories, want 4", len(st))
	}
}

func TestLead(t *testing.T) {
	got, ok := lead(`<figure><img src="x"><figcaption>cap</figcaption></figure><div><hr></div><p>Column</p><div><div><hr></div><p>Window contest</p></div><p>Quotes</p>`)
	if !ok || !strings.Contains(got, "Column") || strings.Contains(got, "contest") || strings.Contains(got, "Quotes") || !strings.Contains(got, "<img") {
		t.Errorf("%t %s", ok, got)
	}
	if _, ok := lead("<p>All one piece</p>"); ok {
		t.Error("found a lead without a divider")
	}
}
