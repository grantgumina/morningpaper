package main

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// The cleaner never copies markup. It walks the parsed page and writes new
// XHTML from a short list of tags, so a bad source page can't produce a bad
// book. Unknown tags vanish and their text stays.

var dropped = set("script style noscript template iframe object embed video audio canvas svg math img picture source button form input select textarea nav figcaption head title")
var inlineTags = map[string]string{"em": "em", "i": "em", "cite": "em", "strong": "strong", "b": "strong", "code": "code", "kbd": "code", "samp": "code", "tt": "code", "sup": "sup", "sub": "sub", "a": "a"}
var blockTags = set("p div section article main header footer aside address h1 h2 h3 h4 h5 h6 ul ol li dl dt dd blockquote pre hr table thead tbody tfoot tr td th caption figure details summary body html center")

func set(s string) map[string]bool {
	m := map[string]bool{}
	for _, f := range strings.Fields(s) {
		m[f] = true
	}
	return m
}

type cleaner struct {
	base  *url.URL
	title string
	words int
	pics  bool // keep pictures as placeholders
	srcs  []string
	seen  map[string]bool
}

// Clean returns XHTML block content for the node and its word count.
func Clean(n *html.Node, base *url.URL, title string) (string, int) {
	out, words, _ := render(n, base, title, false)
	return out, words
}

// render is Clean with the choice to keep pictures. Each kept picture becomes a
// placeholder block (see picBlock) whose number is its place in the address list.
func render(n *html.Node, base *url.URL, title string, pics bool) (string, int, []string) {
	c := &cleaner{base: base, title: norm(title), pics: pics, seen: map[string]bool{}}
	out := c.blocks(n)
	return out, c.words, c.srcs
}

var pictureTags = set("img picture figcaption")

func (c *cleaner) drops(tag string) bool { return dropped[tag] && !(c.pics && pictureTags[tag]) }

func (c *cleaner) isBlock(tag string) bool {
	return blockTags[tag] || c.pics && (tag == "img" || tag == "figcaption")
}

// blocks renders the children of n as a run of block elements.
func (c *cleaner) blocks(n *html.Node) string {
	var out, line strings.Builder
	flush := func() {
		c.paragraph(&out, line.String())
		line.Reset()
	}
	var walk func(*html.Node)
	walk = func(p *html.Node) {
		for k := p.FirstChild; k != nil; k = k.NextSibling {
			if k.Type != html.ElementNode || !(c.isBlock(k.Data) || c.hasBlock(k)) {
				line.WriteString(c.inline(k, false))
				continue
			}
			if c.drops(k.Data) {
				continue
			}
			flush()
			switch k.Data {
			case "img":
				out.WriteString(c.picture(k))
			case "figcaption":
				if t := cleanText(textIn(k)); t != "" && strings.HasSuffix(out.String(), picEnd) {
					out.WriteString(`<p class="caption">` + esc(t) + "</p>\n")
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				text := strings.TrimSpace(c.children(k, false))
				plain := cleanText(textOf(k))
				if plain == "" || (norm(plain) == c.title && out.Len() < 400) {
					break
				}
				tag := "h3"
				if k.Data == "h1" || k.Data == "h2" {
					tag = "h2"
				}
				out.WriteString("<" + tag + ">" + text + "</" + tag + ">\n")
			case "blockquote":
				if in := c.blocks(k); in != "" {
					out.WriteString("<blockquote>\n" + in + "</blockquote>\n")
				}
			case "ul", "ol":
				var items strings.Builder
				for li := k.FirstChild; li != nil; li = li.NextSibling {
					if li.Type == html.ElementNode && !c.drops(li.Data) {
						if in := c.blocks(wrap(li)); in != "" {
							items.WriteString("<li>" + in + "</li>\n")
						}
					}
				}
				if items.Len() > 0 {
					start := ""
					if n, err := strconv.Atoi(attr(k, "start")); err == nil && k.Data == "ol" && n > 1 {
						start = fmt.Sprintf(` start="%d"`, n)
					}
					out.WriteString("<" + k.Data + start + ">\n" + items.String() + "</" + k.Data + ">\n")
				}
			case "pre":
				if t := strings.Trim(xmlSafe(textOf(k)), "\n"); strings.TrimSpace(t) != "" {
					c.words += len(strings.Fields(t))
					out.WriteString("<pre>" + esc(t) + "</pre>\n")
				}
			case "table":
				out.WriteString(c.table(k))
			case "hr":
				out.WriteString("<hr/>\n")
			default:
				walk(k)
				flush()
			}
		}
	}
	walk(n)
	flush()
	return out.String()
}

// wrap lets blocks() treat a list item (or a list nested directly in a list)
// as a container.
func wrap(n *html.Node) *html.Node {
	if n.Data == "li" {
		return n
	}
	return &html.Node{Type: html.ElementNode, Data: "div", FirstChild: shallow(n)}
}

func shallow(n *html.Node) *html.Node {
	c := *n
	c.NextSibling, c.PrevSibling = nil, nil
	return &c
}

var brEdge = regexp.MustCompile(`^(\s|<br/>)+|(\s|<br/>)+$`)
var tagRE = regexp.MustCompile(`<[^>]*>`)

func (c *cleaner) paragraph(out *strings.Builder, s string) {
	s = brEdge.ReplaceAllString(s, "")
	plain := strings.TrimSpace(html.UnescapeString(tagRE.ReplaceAllString(s, " ")))
	if plain == "" {
		return
	}
	c.words += len(strings.Fields(plain))
	out.WriteString("<p>" + s + "</p>\n")
}

func (c *cleaner) table(t *html.Node) string {
	var rows [][]string
	wide := 0
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			if k.Type != html.ElementNode {
				continue
			}
			if k.Data != "tr" {
				if k.Data != "caption" && k.Data != "colgroup" {
					visit(k)
				}
				continue
			}
			var row []string
			for d := k.FirstChild; d != nil; d = d.NextSibling {
				if d.Type == html.ElementNode && (d.Data == "td" || d.Data == "th") {
					text := cleanText(textOf(d))
					c.words += len(strings.Fields(text))
					row = append(row, "<"+d.Data+">"+esc(text)+"</"+d.Data+">")
				}
			}
			if len(row) > 0 {
				rows = append(rows, row)
				wide = max(wide, len(row))
			}
		}
	}
	// A one-column table is page layout, not data.
	visit(t)
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	if wide == 1 {
		for _, r := range rows {
			if text := strings.TrimSpace(tagRE.ReplaceAllString(r[0], "")); text != "" {
				b.WriteString("<p>" + text + "</p>\n")
			}
		}
		return b.String()
	}
	b.WriteString("<table>\n")
	for _, r := range rows {
		b.WriteString("<tr>" + strings.Join(r, "") + "</tr>\n")
	}
	b.WriteString("</table>\n")
	return b.String()
}

func (c *cleaner) children(n *html.Node, inLink bool) string {
	var b strings.Builder
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		b.WriteString(c.inline(k, inLink))
	}
	return b.String()
}

var spaces = regexp.MustCompile(`[ \t\r\n\f]+`)

func (c *cleaner) inline(n *html.Node, inLink bool) string {
	switch n.Type {
	case html.TextNode:
		return esc(spaces.ReplaceAllString(xmlSafe(n.Data), " "))
	case html.ElementNode:
	default:
		return ""
	}
	if dropped[n.Data] {
		return ""
	}
	if n.Data == "br" {
		return "<br/>"
	}
	tag := inlineTags[n.Data]
	href := ""
	if tag == "a" {
		if !inLink {
			href = c.link(attr(n, "href"))
		}
		if href == "" {
			tag = ""
		}
	}
	in := c.children(n, inLink || tag == "a")
	if tag == "" || strings.TrimSpace(in) == "" {
		return in
	}
	if tag == "a" {
		return `<a href="` + esc(href) + `">` + in + "</a>"
	}
	return "<" + tag + ">" + in + "</" + tag + ">"
}

func (c *cleaner) link(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if c.base != nil {
		u = c.base.ResolveReference(u)
	}
	return safeURL(u.String())
}

var hostRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

// safeURL returns raw as a strictly valid http(s) URL, or "" if it can't be one.
func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !hostRE.MatchString(u.Hostname()) {
		return ""
	}
	u.User = nil
	const ok = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~:/?@!$&'()*+,;=%"
	const hexd = "0123456789ABCDEF"
	s, frag, hasFrag := strings.Cut(u.String(), "#")
	fix := func(s string) string {
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			ch := s[i]
			bad := strings.IndexByte(ok, ch) < 0
			if ch == '%' && !(i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2])) {
				bad = true
			}
			if bad {
				b.Write([]byte{'%', hexd[ch>>4], hexd[ch&15]})
			} else {
				b.WriteByte(ch)
			}
		}
		return b.String()
	}
	s = fix(s)
	if hasFrag {
		s += "#" + fix(frag)
	}
	return s
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

func (c *cleaner) hasBlock(n *html.Node) bool {
	if c.drops(n.Data) {
		return false
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if k.Type == html.ElementNode && !c.drops(k.Data) && (c.isBlock(k.Data) || c.hasBlock(k)) {
			return true
		}
	}
	return false
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		if n.Type == html.ElementNode {
			if dropped[n.Data] {
				return
			}
			if n.Data == "br" {
				b.WriteByte('\n')
			}
		}
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			f(k)
		}
	}
	f(n)
	return b.String()
}

// textIn is textOf for the inside of a tag that is itself dropped elsewhere.
func textIn(n *html.Node) string {
	var b strings.Builder
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		b.WriteString(textOf(k))
	}
	return b.String()
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// cleanText turns feed text, which may hold entities or tags, into one plain line.
func cleanText(s string) string {
	return strings.Join(strings.Fields(xmlSafe(html.UnescapeString(s))), " ")
}

func norm(s string) string { return strings.ToLower(cleanText(s)) }

// xmlSafe removes characters that XML 1.0 forbids.
func xmlSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r < 0x7f || r >= 0xa0 && r <= 0xd7ff || r >= 0xe000 && r < 0xfffe || r >= 0x10000 && r&0xfffe != 0xfffe {
			return r
		}
		return -1
	}, strings.ToValidUTF8(s, ""))
}

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

func esc(s string) string { return escaper.Replace(s) }
