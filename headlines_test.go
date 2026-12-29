package main

import (
	"strings"
	"testing"
	"time"
)

func TestHeadlines(t *testing.T) {
	sec := Section{Name: "News", Headlines: 3, Feeds: []Feed{{Name: "A & B"}, {Name: "C"}}}
	var st []Story
	for _, x := range []string{"A & B|one", "C|two", "A & B|three <x>", "C|four"} {
		src, title, _ := strings.Cut(x, "|")
		st = append(st, Story{Source: src, Title: title, URL: "https://example.com/" + title[:3], Summary: "About " + title})
	}
	a := headlines(sec, st)
	if len(a.digest) != 3 || strings.Contains(a.Body, "four") || strings.Index(a.Body, "three") > strings.Index(a.Body, "two") {
		t.Errorf("want three headlines grouped by feed:\n%s", a.Body)
	}
	if err := wellFormed(articlePage(a, time.UTC)); err != nil {
		t.Error(err)
	}
	real := Article{Story: Story{Section: "S", Title: "story"}}
	if l := leads([]Article{a, real}); len(l) != 1 || l[0].Title != "story" {
		t.Errorf("cover: %v", l)
	}
	if got := plainText("<p>Big &amp; <b>bold</b></p><img src=x>"); got != "Big & bold" {
		t.Errorf("got %q", got)
	}
}
