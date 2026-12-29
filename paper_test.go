package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

func clean(t *testing.T, src, title string) (string, int) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://example.com/a/b")
	out, n := Clean(doc, base, title)
	if err := wellFormed("<x>" + out + "</x>"); err != nil {
		t.Fatalf("not well-formed: %v\n%s", err, out)
	}
	return out, n
}

func TestClean(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"attributes and scripts go", `<p onclick="x" style="y">Hi <script>bad()</script><span>there</span></p>`, "<p>Hi there</p>\n"},
		{"loose text becomes a paragraph", `one<div>two</div>three`, "<p>one</p>\n<p>two</p>\n<p>three</p>\n"},
		{"relative link", `<p><a href="/z?a=1&b=2">go</a></p>`, `<p><a href="https://example.com/z?a=1&amp;b=2">go</a></p>` + "\n"},
		{"script link loses its tag", `<p><a href="javascript:x()">go</a></p>`, "<p>go</p>\n"},
		{"odd link characters", `<p><a href="https://e.com/?q={a|b}%zz [1]">go</a></p>`, `<p><a href="https://e.com/?q=%7Ba%7Cb%7D%25zz%20%5B1%5D">go</a></p>` + "\n"},
		{"block inside inline", `<b><p>x</p></b>`, "<p>x</p>\n"},
		{"control characters", "<p>a\x01b\x0bc</p>", "<p>abc</p>\n"},
		{"list", `<ul>junk<li>a<ul><li>b</li></ul></li><li></li></ul>`, "<ul>\n<li><p>a</p>\n<ul>\n<li><p>b</p>\n</li>\n</ul>\n</li>\n</ul>\n"},
		{"list inside list without li", `<ul><li>a</li><ol><li>b</li></ol></ul>`, "<ul>\n<li><p>a</p>\n</li>\n<li><ol>\n<li><p>b</p>\n</li>\n</ol>\n</li>\n</ul>\n"},
		{"list that continues numbering", `<ol start="3"><li>c</li></ol><ul start="3"><li>d</li></ul>`, "<ol start=\"3\">\n<li><p>c</p>\n</li>\n</ol>\n<ul>\n<li><p>d</p>\n</li>\n</ul>\n"},
		{"pre keeps lines", "<pre><code>if a &lt; b {\n  x\n}</code></pre>", "<pre>if a &lt; b {\n  x\n}</pre>\n"},
		{"pictures go", `<figure><img src="x.webp"><figcaption>cap</figcaption></figure><p>x</p>`, "<p>x</p>\n"},
		{"table", `<table><tr><th>a</th><td>b</td></tr></table>`, "<table>\n<tr><th>a</th><td>b</td></tr>\n</table>\n"},
		{"repeated title", `<h1>The Title</h1><h1>Other</h1><p>x</p>`, "<h2>Other</h2>\n<p>x</p>\n"},
		{"trailing breaks", `<p>x<br><br></p><p><br></p>`, "<p>x</p>\n"},
	} {
		if got, _ := clean(t, c.in, "The title"); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func FuzzClean(f *testing.F) {
	f.Add(`<p>a<table><b><li>x</table><a href="//[">q</a>&#0;&#xFFFE;`)
	f.Add(`<svg><p>x</svg><a><div><a href=x>y</a></div></a><ul><ul><li><pre><p>`)
	f.Fuzz(func(t *testing.T, s string) {
		done := make(chan struct{})
		go func() { defer close(done); clean(t, s, "t") }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("cleaner is stuck")
		}
	})
}

func TestPublicAddr(t *testing.T) {
	for a, want := range map[string]bool{"8.8.8.8": true, "192.168.1.4": false, "127.0.0.1": false, "100.100.1.1": false, "169.254.169.254": false, "::1": false, "::ffff:10.0.0.1": false, "2606:4700::1111": true} {
		if got := publicAddr(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
}

func TestFetcherRefusesPrivate(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, _, _, err := NewFetcher(false).get(context.Background(), srv.URL, "*/*"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("got %v", err)
	}
}

// TestRun builds a whole issue from a local test site that includes the
// failures real sites cause. TEST_OUT keeps the book for EPUBCheck.
func TestRun(t *testing.T) {
	now := time.Now()
	para := strings.Repeat("This is placeholder text from a local test page, used to check layout and line breaks on the reader. ", 6)
	good := `<html><head><title>T</title><meta name="author" content="By Test Author"></head><body><nav>menu</nav><article><h1>%s</h1><p>` + para + `</p><h2>A “quoted” heading &amp; more</h2><p>` + para + `<a href="/x?a=1&b={2}">a link</a> <em>and <b>nested</b></em></p><blockquote><p>` + para + `</p></blockquote><ul><li>First point<li>Second point</ul><pre>func main() {
	fmt.Println("a < b && c > d, with a long line to see how wrapping behaves on the device")
}</pre><table><tr><th>Name</th><th>Value</th></tr><tr><td>One</td><td>1</td></tr></table><p>` + para + `</p></article><script>x</script></body></html>`
	mux := http.NewServeMux()
	mux.HandleFunc("/good/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, good, "x")
	})
	mux.HandleFunc("/short", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<p>Too short.</p>")
	})
	mux.HandleFunc("/pdf", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		fmt.Fprint(w, "%PDF-1.7")
	})
	var srv *httptest.Server
	item := func(title, path, extra string, age int) string {
		return fmt.Sprintf("<item><title>%s</title><link>%s%s</link><pubDate>%s</pubDate>%s</item>", title, srv.URL, path, now.AddDate(0, 0, -age).Format(time.RFC1123Z), extra)
	}
	feed := func(path string, items func() string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `<?xml version="1.0"?><rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><title>f</title>`+items()+`</channel></rss>`)
		})
	}
	srv = httptest.NewServer(mux)
	defer srv.Close()
	defer func(old string) { waybackAPI = old }(waybackAPI)
	waybackAPI = srv.URL + "/no-archive" // tests stay off the internet
	feed("/one.xml", func() string {
		return item("Test story one: a longer headline that should wrap on the cover &amp;amp; front page", "/good/1", `<guid>https://news.ycombinator.com/item?id=1</guid>`, 0) +
			item("A PDF", "/pdf", "", 0) + item("Too short", "/short", "", 0) + item("Missing", "/nope", "", 0) +
			`<item><title>Ask HN: text post</title><link>https://news.ycombinator.com/item?id=2</link></item>` +
			item("Test story two", "/good/2", "", 0) + item("Too old", "/good/old", "", 30) + item("Test story six", "/good/6", "", 0)
	})
	feed("/two.xml", func() string {
		return item("Same link again", "/good/1?utm_source=x", "", 0) +
			item("Test story three, from feed text", "/gone", "<content:encoded><![CDATA[<p>"+strings.Repeat(para, 4)+"</p>]]></content:encoded>", 1) +
			item("Test story four", "/good/4", "", 1)
	})
	dir := t.TempDir()
	cfg := filepath.Join(dir, "feeds.json")
	os.WriteFile(cfg, []byte(fmt.Sprintf(`{"title":"TEST ISSUE","articles":4,"sections":[{"name":"First","feeds":[{"name":"One","url":"%s/one.xml"},{"name":"Down","url":"%s/down.xml"}]},{"name":"Second","feeds":[{"name":"Two","url":"%s/two.xml"}]}]}`, srv.URL, srv.URL, srv.URL)), 0o644)
	out := os.Getenv("TEST_OUT")
	if out == "" {
		out = dir
	}

	c, err := loadConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFetcher(true)
	var got []string
	for _, a := range collect(context.Background(), f, c, f.queues(context.Background(), c, now)) {
		got = append(got, a.Title)
	}
	want := "Test story one: a longer headline that should wrap on the cover & front page|Test story two|Test story three, from feed text|Test story four"
	if strings.Join(got, "|") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}
	path, err := run(context.Background(), cfg, out, true, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(path)
}
