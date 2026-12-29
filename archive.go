package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

var waybackAPI = "https://archive.org/wayback/available"

type httpError int

func (e httpError) Error() string { return fmt.Sprintf("HTTP %d", int(e)) }

func gone(err error) bool {
	var h httpError
	if errors.As(err, &h) {
		return h == 404 || h == 410
	}
	var d *net.DNSError
	return errors.As(err, &d) && d.IsNotFound
}

// archiveSites are the hosts archive.today answers on. A submission that ends
// anywhere else (the form's own page, a block page) produced no snapshot.
var archiveSites = []string{"archive.today", "archive.ph", "archive.is", "archive.li", "archive.vn", "archive.md", "archive.fo", "archive.cx", "archive.gg", "archive.je", "archive.lu", "archive.do", "archive.ro", "archive.by", "archive.pm", "archive.icu", "archive.boo", "archive.foo"}

// archivePath is the snapshot part of an archive.today address: /DD-MM-YYYY/ID
// or a bare ID. The site answers on other paths (/submit/, /newest/, ?url=...)
// with its own forms and status pages, which are not copies of anything: the
// submit page echoes the target back as its own URL, so a host-only check
// accepted it as the snapshot and the fetch then read that 73-word stub.
var archivePath = regexp.MustCompile(`^/(?:\d{2}-\d{2}-\d{4}|\d{4}-\d{2}-\d{2}|\d{8})/[^/?#]+|^/[0-9a-zA-Z]{6,}$`)

func archivedURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	for _, s := range archiveSites {
		if host == s {
			return archivePath.MatchString(u.Path)
		}
	}
	return false
}

// looksArchived reports whether addr is a copy served by an archiving site,
// either archive.today or the Wayback Machine.
func looksArchived(addr string) bool {
	u, err := url.Parse(addr)
	if err != nil {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	return archivedURL(addr) || host == "web.archive.org" || host == "archive.org"
}

// browser is one headless Chromium shared by all submissions of a run: starting
// it takes seconds, and archive.today rate-limits clients that reconnect cold.
var browser struct {
	sync.Mutex
	b   *rod.Browser
	err error
	done bool
}

func getBrowser() (*rod.Browser, error) {
	browser.Lock()
	defer browser.Unlock()
	if browser.b != nil && !browser.done {
		return browser.b, nil
	}
	if browser.err != nil && !browser.done {
		return nil, browser.err
	}
	// Pin the binary explicitly. ROD_BROWSER_BIN alone does NOT work: rod v0.116
	// reads defaults only from the -rod command-line flag (defaults.Bin is
	// populated by parseFlag/parse, not from environment variables), so setting
	// the env var in the Dockerfile has no effect and launcher.New() silently
	// falls back to downloading its own Chromium build. That download lands in
	// ~/.cache/rod/browser/chromium-<rev>, where the extracted binary is named
	// "chrome" — which Alpine's musl libc cannot exec (the Google Chrome
	// snapshots are glibc builds), producing the confusing
	// "fork/exec .../chrome: no such file or directory" error even though the
	// file exists. Passing .Bin() disables the auto-download entirely.
	bin := browserBin()
	l := launcher.New()
	if bin != "" {
		l = l.Bin(bin)
	}
	l = l.
		Headless(true).
		Set("no-sandbox").
		Set("disable-gpu").
		Set("disable-dev-shm-usage").
		Set("disable-setuid-sandbox")
	u, err := l.Launch()
	if err != nil {
		browser.err = fmt.Errorf("launching browser: %w", err)
		return nil, browser.err
	}
	b := rod.New().ControlURL(u).Timeout(60 * time.Second)
	if err := b.Connect(); err != nil {
		l.Cleanup()
		browser.err = fmt.Errorf("connecting to browser: %w", err)
		return nil, browser.err
	}
	browser.b, browser.err = b, nil
	log.Printf("headless browser ready for archive.today")
	return b, nil
}

func browserBin() string {
	for _, p := range []string{"/usr/bin/chromium", "/usr/bin/chromium-browser", "/usr/bin/google-chrome"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// browserHTML loads a page with the shared headless browser and returns its
// HTML. archive.today only serves real snapshots to clients holding its
// cookies, so anything read from it should go through the browser.
func (f *Fetcher) browserHTML(ctx context.Context, addr string) ([]byte, error) {
	b, err := getBrowser()
	if err != nil {
		return nil, err
	}
	page, err := b.Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, fmt.Errorf("creating page: %w", err)
	}
	defer page.Close()
	page = page.Context(ctx).Timeout(60 * time.Second)
	if err := page.Navigate(addr); err != nil {
		return nil, fmt.Errorf("opening %s: %w", addr, err)
	}
	if err := page.WaitDOMStable(time.Second, 0); err != nil {
		return nil, fmt.Errorf("waiting for %s: %w", addr, err)
	}
	h, err := page.HTML()
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", addr, err)
	}
	if blocked(h) {
		return nil, errors.New("blocked by the site (CAPTCHA/Cloudflare protection)")
	}
	return []byte(h), nil
}

// stopBrowser closes the shared browser at the end of a run.
func stopBrowser() {
	browser.Lock()
	defer browser.Unlock()
	browser.done = true
	if browser.b != nil {
		browser.b.MustClose()
		browser.b = nil
	}
}

// blocked reports whether the page is archive.today's or the site's own refusal,
// in which case there is nothing to read and the next headline should be tried
// instead of waiting out the retry loop.
var blockedWords = regexp.MustCompile(`(?i)\b(captcha|cloudflare|access denied|are you a robot|too many requests|rate.?limit|temporarily blocked|unusual traffic)\b`)

func blocked(pageHTML string) bool { return blockedWords.MatchString(pageHTML) }

// archiveToday submits targetURL to archive.today and returns the address of
// the snapshot. The result page arrives while the capture is still running, so
// it is reloaded until archive.today stops redirecting; reading it too early is
// what used to fetch the archive's stub page instead of the article.
func archiveToday(ctx context.Context, targetURL string) (string, error) {
	b, err := getBrowser()
	if err != nil {
		return "", err
	}
	page, err := b.Page(proto.TargetCreateTarget{})
	if err != nil {
		return "", fmt.Errorf("creating page: %w", err)
	}
	defer page.Close()
	page = page.Timeout(60 * time.Second)

	form := "https://archive.ph/newest/" + url.QueryEscape(targetURL)
	if err := page.Navigate(form); err != nil {
		return "", fmt.Errorf("opening archive.today: %w", err)
	}
	if err := page.WaitDOMStable(time.Second, 0); err != nil {
		return "", fmt.Errorf("waiting for archive.today: %w", err)
	}
	body, _ := page.HTML()
	if blocked(body) {
		return "", errors.New("archive.today blocked the request (CAPTCHA/Cloudflare protection)")
	}
	if u := page.MustInfo().URL; archivedURL(u) && u != form {
		// archive.today already has a copy; it redirected straight to it.
		return u, nil
	}

	// Ask for a new copy through the same form the site shows, so its cookies
	// and JavaScript challenge apply.
	if in, err := page.Element("input[name=url]"); err == nil {
		in.MustSelectAllText().MustInput(targetURL)
		if btn, err := page.Element("button[type=submit], input[type=submit]"); err == nil {
			if err := btn.Click(proto.InputMouseButtonLeft, 1); err != nil {
				return "", fmt.Errorf("clicking submit: %w", err)
			}
		} else if _, err := in.Eval("this.form.submit()"); err != nil {
			return "", fmt.Errorf("submitting the form: %w", err)
		}
	} else {
		submit := "https://archive.ph/submit/?url=" + url.QueryEscape(targetURL)
		if err := page.Navigate(submit); err != nil {
			return "", fmt.Errorf("submitting to archive.today: %w", err)
		}
	}

	// A capture of a paywalled page takes a while. Reload until the address is a
	// snapshot and the page stops redirecting to itself, which means the copy is
	// finished.
	deadline := time.Now().Add(3 * time.Minute)
	stable := 0
	last := ""
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err := page.WaitDOMStable(time.Second, 0); err != nil {
			break
		}
		u := page.MustInfo().URL
		body, _ := page.HTML()
		if blocked(body) {
			return "", errors.New("archive.today blocked the request (CAPTCHA/Cloudflare protection)")
		}
		if archivedURL(u) && u != last {
			last, stable = u, 0
		} else if archivedURL(u) {
			stable++
			if stable >= 2 && finished(body) {
				return u, nil
			}
		}
		time.Sleep(4 * time.Second)
		if err := page.Reload(); err != nil {
			break
		}
	}
	if u := page.MustInfo().URL; archivedURL(u) {
		return u, nil
	}
	return "", fmt.Errorf("submission failed, final URL: %s", page.MustInfo().URL)
}

// finished reports whether archive.today is done capturing. While a copy is
// being made the page says so and keeps reloading itself.
func finished(body string) bool {
	low := strings.ToLower(body)
	for _, s := range []string{"archive is being created", "taking screenshot", "processing your request", "wait a bit", "this may take a while", "redirecting"} {
		if strings.Contains(low, s) {
			return false
		}
	}
	return true
}

// stripArchiveChrome removes the parts archive.today wraps around the captured
// page, so they neither count as article text nor win the extraction.
func stripArchiveChrome(doc *html.Node) {
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for k := n.FirstChild; k != nil; {
			next := k.NextSibling
			if k.Type == html.ElementNode && archiveChrome(attr(k, "class")+" "+attr(k, "id")) {
				n.RemoveChild(k)
			} else {
				walk(k)
			}
			k = next
		}
	}
	walk(doc)
}

var archiveChromeWord = regexp.MustCompile(`(?i)^(link-to-this-page|article-container|bottom-tools|tools-list|navigation|share|report-issue|banner|warning|js-required|outdated)(-|_|$)`)

func archiveChrome(names string) bool {
	for _, w := range strings.FieldsFunc(names, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }) {
		if archiveChromeWord.MatchString(w) {
			return true
		}
	}
	return false
}


// snapshot finds the archived copy closest to when, or the oldest one if when
// is unknown. The returned address serves the page as saved, without the
// archive's own toolbar.
func (f *Fetcher) snapshot(ctx context.Context, page string, when time.Time) (string, time.Time, error) {
	stamp := "19960101"
	if !when.IsZero() {
		stamp = when.UTC().Format("20060102150405")
	}
	b, _, _, err := f.get(ctx, f.wayback+"?url="+url.QueryEscape(page)+"&timestamp="+stamp, "application/json")
	if err != nil {
		return "", time.Time{}, fmt.Errorf("archive lookup: %w", err)
	}
	var r struct {
		Snapshots struct {
			Closest struct {
				Available              bool
				URL, Timestamp, Status string
			}
		} `json:"archived_snapshots"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", time.Time{}, fmt.Errorf("archive lookup: %w", err)
	}
	c := r.Snapshots.Closest
	if !c.Available || c.Status != "200" {
		return "", time.Time{}, errors.New("no archived copy")
	}
	at, err := time.Parse("20060102150405", c.Timestamp)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("archive lookup: %w", err)
	}
	raw := strings.Replace(c.URL, "/"+c.Timestamp+"/", "/"+c.Timestamp+"id_/", 1)
	if rest, ok := strings.CutPrefix(raw, "http://web.archive.org/"); ok {
		raw = "https://web.archive.org/" + rest
	}
	return raw, at, nil
}

// archived fetches the archived copy of a story.
func (f *Fetcher) archived(ctx context.Context, s Story, minWords int) (Article, error) {
	when := s.Wanted
	if when.IsZero() {
		when = s.Published
	}
	snap, at, err := f.snapshot(ctx, s.URL, when)
	if err != nil {
		return Article{}, err
	}
	s.openCopy = true
	a, err := f.page(ctx, s, snap, minWords)
	if err != nil {
		return Article{}, fmt.Errorf("archived copy: %w", err)
	}
	if a.Preview {
		return Article{}, errors.New("archived copy is subscriber-only")
	}
	a.Archived = at
	return a, nil
}

// savePage asks the Wayback Machine to copy a page now and waits for its
// address. It is slower than archive.today but does not fight over cookies, so
// it can run while archive.today is being blocked or rate limited.
func (f *Fetcher) savePage(ctx context.Context, targetURL string) (string, error) {
status := "https://web.archive.org/save/" + targetURL
for try := 0; try < 3; try++ {
req, err := http.NewRequestWithContext(ctx, "GET", status, nil)
if err != nil {
return "", err
}
resp, err := f.client.Do(req)
if err != nil {
return "", fmt.Errorf("wayback save: %w", err)
}
loc := resp.Header.Get("Content-Location")
io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
resp.Body.Close()
if resp.StatusCode == 200 && strings.HasPrefix(loc, "/web/") {
return "https://web.archive.org" + loc, nil
}
select {
case <-ctx.Done():
return "", ctx.Err()
case <-time.After(20 * time.Second):
}
}
return "", errors.New("wayback save: the copy did not finish")
}

// headline reads a paywalled story from a copy made today. The site itself is
// not asked for anything, so this never hands the paper's address to the
// publisher's bot filter; that filter is also why the archived page must be
// fetched with a browser identity rather than the feed user agent.
func (f *Fetcher) headline(ctx context.Context, s Story, minWords int) (Article, error) {
snap, err := f.copy(ctx, s.URL)
if err != nil {
return Article{}, err
}
a, e := f.browserPage(ctx, s, snap, minWords)
if e == nil {
return a, nil
}
// A copy taken while the capture was still running, or one of the blocked
// page, has no text in it. Try the other archiving service before giving up.
other := "archive.today"
if archivedURL(snap) {
other = "Wayback Machine"
snap = ""
}
log.Printf("%s: %s copy unusable (%v), trying the %s", s.Title, "archive.today", e, other)
if snap == "" {
if alt, err := f.copyElsewhere(ctx, s.URL); err == nil {
if b, e2 := f.browserPage(ctx, s, alt, minWords); e2 == nil {
return b, nil
} else {
e = e2
}
}
}
return Article{}, e
}

// copy asks archive.today for a copy of the page, falling back to the Wayback
// Machine when archive.today refuses this client.
func (f *Fetcher) copy(ctx context.Context, page string) (string, error) {
snap, err := archiveToday(ctx, page)
if err == nil {
log.Printf("archived %s to %s", page, snap)
return snap, nil
}
log.Printf("archive.today failed for %s: %v", page, err)
alt, e := f.savePage(ctx, page)
if e != nil {
return "", fmt.Errorf("%w; wayback: %v", err, e)
}
log.Printf("archived %s to %s", page, alt)
return alt, nil
}

// copyElsewhere gets a copy from the service that copy did not use.
func (f *Fetcher) copyElsewhere(ctx context.Context, page string) (string, error) {
return f.savePage(ctx, page)
}

// browserPage reads an archived copy with the same identity the archiver used
// when it captured it, because some archives serve a different page to clients
// they consider robots.
func (f *Fetcher) browserPage(ctx context.Context, s Story, addr string, minWords int) (Article, error) {
browserUA := "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
old := f.userAgent
f.userAgent = browserUA
a, err := f.page(ctx, s, addr, minWords)
f.userAgent = old
if err != nil {
return a, err
}
if !a.Preview {
a.Archived = time.Now()
}
if f.pictures {
f.addPictures(ctx, &a)
}
return a, nil
}
