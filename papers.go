package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// papersFolder, inside the issues folder, holds finished articles waiting for an
// issue, such as summaries of academic papers. Each is one HTML file.
const papersFolder = "papers"

const maxPaperFile = 20 << 20

// papers returns the waiting articles that no sent issue has had, by file name.
// They are extra: they don't count toward the size of the paper. A file that
// can't be used is logged and never stops the issue.
func (f *Fetcher) papers(ctx context.Context, dir string) []Article {
	files, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("papers: %v", err)
		}
		return nil
	}
	var out []Article
	for _, e := range files {
		name := e.Name()
		if !e.Type().IsRegular() || strings.HasPrefix(name, ".") || filepath.Ext(name) != ".html" || f.sent[Story{Paper: name}.key()] {
			continue
		}
		a, err := readPaper(filepath.Join(dir, name), f.pictures)
		if err != nil {
			log.Printf("skipped paper: %s: %v", name, err)
			continue
		}
		f.addPictures(ctx, &a)
		log.Printf("kept: [%s] %s (%d words, %d pictures, %d left out)", a.Section, a.Title, a.Words, len(a.Pics), a.LeftOut)
		out = append(out, a)
	}
	return out
}

func readPaper(path string, pics bool) (Article, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Article{}, err
	}
	if info.Size() > maxPaperFile {
		return Article{}, errors.New("file too large")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Article{}, err
	}
	doc, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return Article{}, err
	}
	a := Article{Story: Story{Section: "Papers", Paper: filepath.Base(path)}, embedded: map[string][]byte{}}
	var unusable []*html.Node
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.Data {
		case "title":
			if a.Title == "" {
				a.Title = cleanText(textIn(n))
			}
		case "meta":
			v := cleanText(attr(n, "content"))
			switch attr(n, "name") {
			case "source":
				a.Source = v
			case "url":
				a.URL = safeURL(v)
			case "author":
				a.Byline = v
			case "description":
				a.Excerpt = v
			case "date":
				if a.Published, err = time.Parse("2006-01-02", v); err != nil {
					return Article{}, fmt.Errorf("date must look like 2026-12-31: %q", v)
				}
			}
		case "img":
			// Only pictures inside the file are printed; nothing is downloaded.
			data, ok := dataPicture(attr(n, "src"))
			if !ok {
				unusable = append(unusable, n)
				continue
			}
			src := fmt.Sprintf("https://embedded.invalid/%d", len(a.embedded))
			a.embedded[src] = data
			alt := attr(n, "alt")
			n.Attr = []html.Attribute{{Key: "src", Val: src}, {Key: "alt", Val: alt}}
		}
	}
	for _, n := range unusable {
		n.Parent.RemoveChild(n)
	}
	if a.Title == "" || a.Source == "" {
		return Article{}, errors.New("needs a <title> and a source")
	}
	base, _ := url.Parse(a.URL)
	a.Body, a.Words, a.srcs = render(doc, base, a.Title, pics)
	if a.Words == 0 {
		return Article{}, errors.New("no text")
	}
	return a, nil
}

// dataPicture decodes a picture written into the page as a data: address.
func dataPicture(src string) ([]byte, bool) {
	head, data, ok := strings.Cut(src, ",")
	if !ok || !strings.HasPrefix(head, "data:image/") || !strings.HasSuffix(head, ";base64") {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(data), ""))
	return b, err == nil
}
