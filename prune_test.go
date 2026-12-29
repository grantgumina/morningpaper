package main

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

func TestPrune(t *testing.T) {
	doc, _ := html.Parse(strings.NewReader(`<body class="comments"><article class="post"><p>story about comments</p><div id="newsletter-inline">sign up</div></article><div class="x comments-area"><ol><li>nice</li></ol></div><section class="author-bio">bio</section><p class="no-comments-here">stays</p></body>`))
	prune(doc)
	if got := strings.TrimSpace(textOf(doc)); got != "story about commentsstays" {
		t.Errorf("got %q", got)
	}
}

func TestPaywalled(t *testing.T) {
	for s, want := range map[string]bool{`{"isAccessibleForFree":false}`: true, `{"isAccessibleForFree": "False"}`: true, `{"isAccessibleForFree":true}`: false, ``: false} {
		if paywalled([]byte(s)) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
}

func TestTrimTail(t *testing.T) {
	long := strings.Repeat("<p>words in the story</p>\n", 20)
	if got := trimTail(long + "<h3>Further Reading</h3>\n<p>links</p>\n"); got != long {
		t.Errorf("tail kept: %q", got[len(long):])
	}
	early := "<h2>Related</h2>\n" + long
	if trimTail(early) != early {
		t.Error("cut a heading near the top")
	}
}

func TestLeads(t *testing.T) {
	var arts []Article
	for _, s := range []string{"a1", "a2", "b1", "c1", "c2"} {
		arts = append(arts, Article{Story: Story{Section: s[:1], Title: s}})
	}
	var got []string
	for _, a := range leads(arts) {
		got = append(got, a.Title)
	}
	if strings.Join(got, " ") != "a1 b1 c1 a2 c2" {
		t.Errorf("got %v", got)
	}
}

func TestDay(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"2014-09-23T00:00:00Z": "September 23, 2014", "2014-09-23T03:00:00Z": "September 22, 2014", "2014-09-23T20:00:00Z": "September 23, 2014"} {
		at, _ := time.Parse(time.RFC3339, in)
		if got := day(at, la); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestPictureLeftovers(t *testing.T) {
	if got := embedHeading.ReplaceAllString("<p>a</p>\n<h3>Share this Image On Your Site</h3>\n<p>b</p>\n", ""); got != "<p>a</p>\n<p>b</p>\n" {
		t.Errorf("got %q", got)
	}
	doc, _ := html.Parse(strings.NewReader(`<p><img src="a.png" width="560"><img src="t.gif" width="1" height="1"></p><figure><img src="b.png"></figure>`))
	if n := pictures(doc); n != 2 {
		t.Errorf("counted %d pictures, want 2", n)
	}
}
