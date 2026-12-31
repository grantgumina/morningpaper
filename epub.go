package main

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const css = `body { margin: 0; padding: 0; }
h1 { font-size: 1.5em; line-height: 1.2; margin: 0.6em 0 0.3em; text-align: left; }
h2 { font-size: 1.2em; margin: 1.2em 0 0.4em; text-align: left; }
h3 { font-size: 1.05em; margin: 1em 0 0.3em; text-align: left; }
p { margin: 0 0 0.7em; }
pre { font-family: monospace; font-size: 0.75em; white-space: pre-wrap; margin: 0.8em 0; }
code { font-family: monospace; font-size: 0.9em; }
blockquote { margin: 0.8em 1.2em; font-style: italic; }
table { border-collapse: collapse; font-size: 0.8em; margin: 0.8em 0; }
td, th { border: 1px solid #888; padding: 0.2em 0.4em; text-align: left; vertical-align: top; }
.kicker { font-size: 0.8em; margin: 0; text-transform: uppercase; letter-spacing: 0.08em; }
.source { font-weight: bold; margin: 0 0 0.2em; }
.meta { font-size: 0.85em; margin: 0 0 1.4em; }
.end { font-size: 0.85em; margin-top: 1.6em; border-top: 1px solid #888; padding-top: 0.6em; }
.masthead { text-align: center; font-size: 2em; margin: 0.4em 0 0; }
.date { text-align: center; border-bottom: 1px solid #888; padding-bottom: 0.6em; margin-bottom: 1em; }
.pic { margin: 0.8em 0 0.3em; text-align: center; }
.pic img { max-width: 100%; }
.caption { font-size: 0.8em; margin: 0 0 1em; }
.item { margin: 0 0 0.1em; font-weight: bold; }
.sub { font-size: 0.85em; margin: 0 0 0.9em; }
`

func page(title, body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" lang="en" xml:lang="en">
<head><meta charset="UTF-8"/><title>` + esc(title) + `</title><link rel="stylesheet" type="text/css" href="style.css"/></head>
<body>
` + body + `</body>
</html>
`
}

type group struct {
	name string
	idx  []int
}

func grouped(arts []Article) []group {
	var gs []group
	at := map[string]int{}
	for i, a := range arts {
		j, ok := at[a.Section]
		if !ok {
			j = len(gs)
			at[a.Section] = j
			gs = append(gs, group{name: a.Section})
		}
		gs[j].idx = append(gs[j].idx, i)
	}
	return gs
}

func file(i int) string { return fmt.Sprintf("article-%02d.xhtml", i+1) }

func frontPage(title, date string, arts []Article) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<h1 class=\"masthead\">%s</h1>\n<p class=\"date\">%s</p>\n", esc(title), esc(date))
	for _, g := range grouped(arts) {
		fmt.Fprintf(&b, "<h2>%s</h2>\n", esc(g.name))
		for _, i := range g.idx {
			a := arts[i]
			fmt.Fprintf(&b, "<p class=\"item\"><a href=\"%s\">%s</a></p>\n<p class=\"sub\">%s, %d min", file(i), esc(a.Title), esc(a.Source), a.Minutes())
			if a.Preview {
				b.WriteString(", free preview only")
			}
			if a.Excerpt != "" {
				b.WriteString("<br/>" + esc(a.Excerpt))
			}
			b.WriteString("</p>\n")
		}
	}
	return page(title, b.String())
}

// day formats a date for the reader's time zone. Exactly midnight UTC means the
// source gave a day without a time, and shifting it would print the day before.
func day(t time.Time, loc *time.Location) string {
	if u := t.UTC(); u.Equal(u.Truncate(24 * time.Hour)) {
		return u.Format("January 2, 2006")
	}
	return t.In(loc).Format("January 2, 2006")
}

func articlePage(a Article, loc *time.Location) string {
	meta := []string{}
	if a.Byline != "" {
		meta = append(meta, a.Byline)
	}
	if !a.Published.IsZero() {
		meta = append(meta, day(a.Published, loc))
	}
	meta = append(meta, fmt.Sprintf("%d min", a.Minutes()))
	if a.LeftOut == 1 {
		meta = append(meta, "1 picture left out")
	} else if a.LeftOut > 1 {
		meta = append(meta, fmt.Sprintf("%d pictures left out", a.LeftOut))
	}
	if !a.Archived.IsZero() {
		meta = append(meta, "archived copy from "+a.Archived.Format("January 2, 2006"))
	}
	if a.Preview {
		meta = append(meta, "free preview only")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<p class=\"kicker\">%s</p>\n<h1>%s</h1>\n<p class=\"source\">From %s</p>\n<p class=\"meta\">%s</p>\n%s", esc(a.Section), esc(a.Title), esc(a.Source), esc(strings.Join(meta, " · ")), a.Body)
	var links []string
	if u := safeURL(a.URL); u != "" {
		links = append(links, `<a href="`+esc(u)+`">Read the original</a>`)
	}
	if u := safeURL(a.Comments); u != "" {
		links = append(links, `<a href="`+esc(u)+`">Hacker News discussion</a>`)
	}
	if len(links) > 0 {
		b.WriteString(`<p class="end">` + strings.Join(links, " · ") + "</p>\n")
	}
	return page(a.Title, b.String())
}

// wellFormed is the last gate: one bad page makes Kindle reject the whole book.
func wellFormed(s string) error {
	d := xml.NewDecoder(strings.NewReader(s))
	for {
		if _, err := d.Token(); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}

func buildEPUB(title string, now time.Time, arts []Article) ([]byte, error) {
	date := now.Format("Monday, January 2, 2006")
	full := title + ", " + now.Format("Jan 2, 2006")
	cover, err := coverPNG(title, now, arts)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 16)
	rand.Read(id)
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	uuid := fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])

	files := map[string]string{"OEBPS/front.xhtml": frontPage(title, date, arts), "OEBPS/style.css": css}
	var manifest, spine, nav, ncx strings.Builder
	for i, a := range arts {
		files["OEBPS/"+file(i)] = articlePage(placePictures(a, i), now.Location())
		for j := range a.Pics {
			fmt.Fprintf(&manifest, "<item id=\"p%d-%d\" href=\"%s\" media-type=\"image/jpeg\"/>\n", i+1, j+1, picFile(i, j))
		}
		fmt.Fprintf(&manifest, "<item id=\"a%d\" href=\"%s\" media-type=\"application/xhtml+xml\"/>\n", i+1, file(i))
	}
	nav.WriteString("<li><a href=\"front.xhtml\">Front page</a></li>\n")
	order := 1
	point := func(label, src string) {
		fmt.Fprintf(&ncx, "<navPoint id=\"n%d\" playOrder=\"%d\"><navLabel><text>%s</text></navLabel><content src=\"%s\"/>", order, order, esc(label), src)
		order++
	}
	point("Front page", "front.xhtml")
	ncx.WriteString("</navPoint>\n")
	for _, g := range grouped(arts) {
		fmt.Fprintf(&nav, "<li><span>%s</span><ol>\n", esc(g.name))
		for _, i := range g.idx {
			fmt.Fprintf(&nav, "<li><a href=\"%s\">%s</a></li>\n", file(i), esc(arts[i].Title))
			point(arts[i].Title, file(i))
			ncx.WriteString("</navPoint>\n")
			fmt.Fprintf(&spine, "<itemref idref=\"a%d\"/>\n", i+1)
		}
		nav.WriteString("</ol></li>\n")
	}
	files["OEBPS/nav.xhtml"] = page("Contents", "<nav epub:type=\"toc\" id=\"toc\"><h1>Contents</h1><ol>\n"+nav.String()+"</ol></nav>\n")
	files["OEBPS/toc.ncx"] = `<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><head><meta name="dtb:uid" content="` + uuid + `"/></head>
<docTitle><text>` + esc(full) + "</text></docTitle><navMap>\n" + ncx.String() + "</navMap></ncx>\n"
	files["OEBPS/content.opf"] = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id" xml:lang="en">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="id">` + uuid + `</dc:identifier>
<dc:title>` + esc(full) + `</dc:title>
<dc:language>en</dc:language>
<dc:creator>` + esc(title) + `</dc:creator>
<dc:date>` + now.Format("2006-01-02") + `</dc:date>
<meta property="dcterms:modified">` + now.UTC().Format("2006-01-02T15:04:05Z") + `</meta>
<meta name="cover" content="cover"/>
</metadata>
<manifest>
<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
<item id="css" href="style.css" media-type="text/css"/>
<item id="cover" href="cover.png" media-type="image/png" properties="cover-image"/>
<item id="front" href="front.xhtml" media-type="application/xhtml+xml"/>
` + manifest.String() + "</manifest>\n<spine toc=\"ncx\">\n<itemref idref=\"front\"/>\n" + spine.String() + "</spine>\n</package>\n"
	files["META-INF/container.xml"] = `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>
`
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	// The EPUB spec wants mimetype first and uncompressed.
	w, err := z.CreateRaw(&zip.FileHeader{Name: "mimetype", Method: zip.Store, CRC32: 0x2cab616f, CompressedSize64: 20, UncompressedSize64: 20})
	if err != nil {
		return nil, err
	}
	io.WriteString(w, "application/epub+zip")
	names := []string{"META-INF/container.xml", "OEBPS/content.opf", "OEBPS/nav.xhtml", "OEBPS/toc.ncx", "OEBPS/style.css", "OEBPS/front.xhtml"}
	for i := range arts {
		names = append(names, "OEBPS/"+file(i))
	}
	for _, n := range names {
		if n != "OEBPS/style.css" {
			if err := wellFormed(files[n]); err != nil {
				return nil, fmt.Errorf("%s is not well-formed: %w", n, err)
			}
		}
		w, err := z.Create(n)
		if err != nil {
			return nil, err
		}
		io.WriteString(w, files[n])
	}
	if w, err = z.Create("OEBPS/cover.png"); err != nil {
		return nil, err
	}
	w.Write(cover)
	for i, a := range arts {
		for j, p := range a.Pics {
			w, err := z.CreateHeader(&zip.FileHeader{Name: "OEBPS/" + picFile(i, j), Method: zip.Store})
			if err != nil {
				return nil, err
			}
			w.Write(p.JPEG)
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
