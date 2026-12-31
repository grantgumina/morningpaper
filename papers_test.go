package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPapers(t *testing.T) {
	addr, got := fakeSMTP(t, 0)
	m := &Mailer{Host: addr, User: "me@example.com", Password: "p", Kindle: []string{"k@example.com"}}
	p := testPaper(t)
	dir := filepath.Join(p.out, papersFolder)
	os.MkdirAll(dir, 0o755)
	var pic bytes.Buffer
	png.Encode(&pic, image.NewGray(image.Rect(0, 0, 200, 100)))
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	good := `<title>A &amp; B</title><meta name="source" content="arXiv"><meta name="url" content="https://example.com/p"><meta name="date" content="2026-01-02">
<p>One finding.</p><figure><img alt="Chart" src="data:image/png;base64,` + base64.StdEncoding.EncodeToString(pic.Bytes()) + `"><figcaption>Figure 1</figcaption></figure><img src="https://example.com/tracker.png">`
	write("good.html", good)
	write("notitle.html", "<p>No title</p>")
	write("baddate.html", `<title>T</title><meta name="source" content="S"><meta name="date" content="May"><p>x</p>`)
	write(".hidden.html", good)
	write("notes.txt", "x")

	f := NewFetcher(true)
	f.pictures = true
	as := f.papers(context.Background(), dir)
	if len(as) != 1 {
		t.Fatalf("got %d papers, want 1", len(as))
	}
	a := as[0]
	if a.Title != "A & B" || a.Source != "arXiv" || a.Section != "Papers" || a.URL != "https://example.com/p" || len(a.Pics) != 1 || a.LeftOut != 0 || !strings.Contains(a.Body, "Figure 1") || strings.Contains(a.Body, "tracker") {
		t.Errorf("%+v", a)
	}

	// The paper goes into one issue, on top of the usual three stories, and the
	// next issue doesn't repeat it.
	now := time.Now()
	if err := p.sendIssue(context.Background(), m, now, false); err != nil {
		t.Fatal(err)
	}
	<-got
	h, err := loadHistory(p.out)
	if err != nil || len(h) != 1 || len(h[0].Titles) != 4 || h[0].Titles[0] != "A & B" || h[0].Stories[0] != "paper:good.html" {
		t.Fatalf("%+v %v", h, err)
	}
	f.sent = h.stories()
	if as := f.papers(context.Background(), dir); len(as) != 0 {
		t.Errorf("a sent paper came back")
	}
	write("second.html", good)
	if as := f.papers(context.Background(), dir); len(as) != 1 {
		t.Errorf("a new file should print even with the same link, got %d", len(as))
	}
}

func TestNoPapersFolder(t *testing.T) {
	if as := NewFetcher(true).papers(context.Background(), filepath.Join(t.TempDir(), "none")); as != nil {
		t.Errorf("got %v", as)
	}
}
