package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/mmcdole/gofeed"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const maxBody = 8 << 20

type Fetcher struct {
	client         *http.Client
	wayback        string
	preferArchived bool
	pictures       bool
	sent           map[string]bool // stories from earlier issues
	picBudget      int             // bytes of pictures the issue may still take
	userAgent      string          // browser identity for f.page, which reads article HTML
}

// NewFetcher returns a client that refuses private, loopback and Tailscale
// addresses, because story links come from strangers and this will run inside a
// home network. allowPrivate is for tests and for running behind a local proxy.
func NewFetcher(allowPrivate bool) *Fetcher {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		d.Control = func(_, addr string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(addr)
			if err != nil {
				return err
			}
			if !publicAddr(ap.Addr()) {
				return fmt.Errorf("refusing non-public address %s", ap.Addr())
			}
			return nil
		}
	}
	return &Fetcher{wayback: waybackAPI, picBudget: maxPicBytes, client: &http.Client{
		Timeout: 25 * time.Second,
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         d.DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			ForceAttemptHTTP2:   true,
		},
	}}
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

func (f *Fetcher) get(ctx context.Context, u, accept string) (body []byte, ctype string, final *url.URL, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, "", nil, err
	}
	ua := f.userAgent
	if ua == "" {
		ua = "Mozilla/5.0 (compatible; morningpaper/0.1)"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", accept)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, "", nil, httpError(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, "", nil, err
	}
	if len(b) > maxBody {
		return nil, "", nil, errors.New("page too large")
	}
	return b, resp.Header.Get("Content-Type"), resp.Request.URL, nil
}

// Story is one candidate from a feed.
type Story struct {
	Section, Source, Title, URL, Comments string
	Published                             time.Time
	Wanted                                time.Time // which archived copy a listed link asks for; not a publication date
	FeedHTML                              string
	Summary                               string // the feed's own short description
	FeedOnly                              bool   // use FeedHTML and request nothing else from the site
	openCopy                              bool   // being read from the Wayback Machine's raw copy of an open page, which adds nothing to it
}

func (f *Fetcher) Feed(ctx context.Context, section string, feed Feed, oldest time.Time) ([]Story, error) {
	b, _, _, err := f.get(ctx, feed.URL, "application/rss+xml, application/atom+xml, application/xml;q=0.9, */*;q=0.5")
	if err != nil {
		return nil, err
	}
	parsed, err := gofeed.NewParser().Parse(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	var out []Story
	for _, it := range parsed.Items {
		s := Story{Section: section, Source: feed.Name, Title: cleanText(it.Title), URL: strings.TrimSpace(it.Link), FeedHTML: it.Content, Summary: plainText(it.Description), FeedOnly: feed.FeedOnly}
		if it.PublishedParsed != nil {
			s.Published = *it.PublishedParsed
		} else if it.UpdatedParsed != nil {
			s.Published = *it.UpdatedParsed
		}
		if !s.Published.IsZero() && s.Published.Before(oldest) {
			continue
		}
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || s.Title == "" {
			continue
		}
		if u.Hostname() == "news.ycombinator.com" { // text post, no article
			continue
		}
		if strings.HasPrefix(it.GUID, "https://news.ycombinator.com/item") {
			s.Comments = it.GUID
			s.Source = strings.TrimPrefix(u.Hostname(), "www.")
		}
		out = append(out, s)
	}
	return out, nil
}

// Article is a cleaned story ready for the book. Body is well-formed XHTML.
type Article struct {
	Story
	Byline, Excerpt, Body string
	Words                 int
	LeftOut               int // pictures that were left out
	Pics                  []Pic
	srcs                  []string
	digest                []Story   // the headlines, when this is a page of headlines
	Archived              time.Time // when the archived copy was saved, if one was used
	Preview               bool      // the site shows only the start to non-subscribers
}

func (a Article) Minutes() int { return max(1, (a.Words+115)/230) }

// Article downloads and cleans a story. If the page can't be used, it tries the
// text the feed itself carried, which some blogs publish in full.
func (f *Fetcher) Article(ctx context.Context, s Story, minWords int) (Article, error) {
	a, err := f.text(ctx, s, minWords)
	if err != nil {
		return a, err
	}
	if f.pictures && !s.FeedOnly {
		f.addPictures(ctx, &a)
	}
	return a, nil
}

func (f *Fetcher) text(ctx context.Context, s Story, minWords int) (Article, error) {
	if s.FeedOnly {
		return f.feedText(s, minWords)
	}
	a, err := f.page(ctx, s, s.URL, minWords)
	if gone(err) || err == nil && f.preferArchived && !a.Preview {
		old, e := f.archived(ctx, s, minWords)
		if e == nil {
			return old, nil
		}
		if err != nil {
			err = fmt.Errorf("%w; %v", err, e)
		}
	}
	if err == nil {
		return a, nil
	}
	if a, e := f.feedText(s, minWords); e == nil {
		return a, nil
	}
	return Article{}, err
}

// feedText cleans the text the feed itself carried.
func (f *Fetcher) feedText(s Story, minWords int) (Article, error) {
	doc, err := html.Parse(strings.NewReader(s.FeedHTML))
	if err != nil {
		return Article{}, err
	}
	base, err := url.Parse(s.URL)
	if err != nil {
		return Article{}, err
	}
	left := pictures(doc)
	body, words, srcs := render(doc, base, s.Title, f.pictures && !s.FeedOnly)
	if words < minWords {
		return Article{}, fmt.Errorf("feed text too short (%d words)", words)
	}
	return Article{Story: s, Body: body, Words: words, LeftOut: left, srcs: srcs}, nil
}

// page reads the story from addr, which is its own address or an archived copy.
func (f *Fetcher) page(ctx context.Context, s Story, addr string, minWords int) (Article, error) {
	archive := addr != s.URL && looksArchived(addr)
	b, ctype, final, err := f.get(ctx, addr, "text/html, application/xhtml+xml")
	if err != nil {
		return Article{}, err
	}
	if mt, _, _ := mime.ParseMediaType(ctype); mt != "text/html" && mt != "application/xhtml+xml" {
		return Article{}, fmt.Errorf("not a web page (%s)", ctype)
	}
	if archive { // links in an archived page belong to the original site
		if final, err = url.Parse(s.URL); err != nil {
			return Article{}, err
		}
	}
	a, err := f.article(s, b, ctype, final, addr, minWords)
	// archive.today serves a stub to plain HTTP clients that lack its cookies;
	// the browser that captured the copy can read it back, so retry with that.
	if err != nil && archivedURL(addr) {
		if h, e := f.browserHTML(context.WithoutCancel(ctx), addr); e == nil {
			return f.article(s, h, "text/html; charset=utf-8", final, addr, minWords)
		}
	}
	return a, err
}

// article turns the bytes of a page into an Article; addr is where they came from.
func (f *Fetcher) article(s Story, b []byte, ctype string, final *url.URL, addr string, minWords int) (Article, error) {
	archive := looksArchived(addr) && !s.openCopy
	r, err := charset.NewReader(bytes.NewReader(b), ctype)
	if err != nil {
		return Article{}, err
	}
	doc, err := html.Parse(r)
	if err != nil {
		return Article{}, err
	}
	prune(doc)
	if archive {
		stripArchiveChrome(doc)
	}
	art, err := readability.FromDocument(doc, final)
	if err != nil {
		return Article{}, err
	}
	if art.Node == nil {
		return Article{}, errors.New("no article text found")
	}
	body, words, srcs := render(art.Node, final, s.Title, f.pictures)
	body = embedHeading.ReplaceAllString(trimTail(body), "")
	// An archive's copy of a blocked page is only the site's error notice, and
	// the archive's own chrome adds a few dozen words on top of it. Either way
	// there is no story here, so report that instead of the word count, which
	// would otherwise be the same unhelpful number for every such page.
	if n := len(strings.Fields(html.UnescapeString(tagRE.ReplaceAllString(body, " ")))); archive && words-n < minWords {
		return Article{}, fmt.Errorf("archived copy has no article text (%d words of archive chrome)", n)
	}
	if words < minWords {
		return Article{}, fmt.Errorf("too short (%d words)", words)
	}
	by := byline(art.Byline())
	if strings.EqualFold(by, s.Source) {
		by = ""
	}
	return Article{Story: s, Byline: by, Excerpt: shorten(cleanText(art.Excerpt()), 200), Body: body, Words: words, LeftOut: pictures(art.Node), srcs: srcs, Preview: paywalled(b)}, nil
}

func byline(s string) string {
	s = cleanText(s)
	if len(s) > 3 && strings.EqualFold(s[:3], "by ") {
		s = s[3:]
	}
	if strings.Contains(s, "://") {
		return ""
	}
	return shorten(s, 80)
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

// plainText strips the tags some feeds put in their descriptions.
func plainText(s string) string {
	doc, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return ""
	}
	return cleanText(textOf(doc))
}
