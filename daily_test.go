package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSMTP accepts mail on localhost, or refuses the first `refuse` messages.
func fakeSMTP(t *testing.T, refuse int) (addr string, got chan []byte) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got = make(chan []byte, 10)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			r := bufio.NewReader(c)
			say := func(s string) { fmt.Fprintf(c, "%s\r\n", s) }
			say("220 test")
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					break
				}
				switch cmd := strings.ToUpper(strings.Fields(l + " x")[0]); cmd {
				case "EHLO":
					say("250-test\r\n250 AUTH PLAIN")
				case "AUTH":
					say("235 ok")
				case "DATA":
					if refuse > 0 {
						refuse--
						say("451 try later")
						continue
					}
					say("354 go")
					var b bytes.Buffer
					for {
						l, err := r.ReadString('\n')
						if err != nil || l == ".\r\n" {
							break
						}
						b.WriteString(strings.TrimPrefix(l, "."))
					}
					got <- b.Bytes()
					say("250 ok")
				case "QUIT":
					say("221 bye")
				default:
					say("250 ok")
				}
			}
			c.Close()
		}
	}()
	return ln.Addr().String(), got
}

func testPaper(t *testing.T) App {
	text := strings.Repeat("Words in a test story, enough to count. ", 60)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/feed" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, "<article><p>%s</p></article>", text)
			return
		}
		fmt.Fprint(w, `<rss version="2.0"><channel><title>f</title>`)
		for i := range 5 {
			fmt.Fprintf(w, "<item><title>Story %d</title><link>%s/%d</link></item>", i, srv.URL, i)
		}
		fmt.Fprint(w, "</channel></rss>")
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "feeds.json")
	os.WriteFile(cfg, []byte(fmt.Sprintf(`{"title":"Tést","articles":3,"sections":[{"name":"S","feeds":[{"name":"F","url":"%s/feed"}]}]}`, srv.URL)), 0o644)
	return App{cfg, filepath.Join(dir, "issues"), true}
}

func TestSendIssue(t *testing.T) {
	addr, got := fakeSMTP(t, 0)
	m := &Mailer{Host: addr, User: "me@example.com", Password: "p", Kindle: []string{"k@example.com"}}
	p := testPaper(t)
	now := time.Now()
	if err := p.sendIssue(context.Background(), m, now, false); err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(<-got))
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject")); !strings.HasPrefix(s, "Tést, ") {
		t.Errorf("subject %q", s)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	parts.NextPart()
	part, err := parts.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	book, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
	files, _ := filepath.Glob(filepath.Join(p.out, "*.epub"))
	if err != nil || len(files) != 1 || part.FileName() != filepath.Base(files[0]) {
		t.Fatalf("attachment %q, files %v, %v", part.FileName(), files, err)
	}
	if disk, _ := os.ReadFile(files[0]); !bytes.Equal(disk, book) {
		t.Error("the attachment differs from the issue on disk")
	}
	if err := p.sendIssue(context.Background(), m, now, false); err != errAlreadySent {
		t.Errorf("second send today: %v", err)
	}
	// Three of the five stories are used up, which leaves too few for tomorrow.
	if err := p.sendIssue(context.Background(), m, now.AddDate(0, 0, 1), false); err == nil || !strings.Contains(err.Error(), "only 2 usable") {
		t.Errorf("stories should not repeat: %v", err)
	}
}

func TestRetryAndNotice(t *testing.T) {
	addr, got := fakeSMTP(t, 1)
	m := &Mailer{Host: addr, User: "me@example.com", Password: "p", Kindle: []string{"k@example.com"}}
	testPaper(t).sendWithRetry(context.Background(), m, time.Millisecond)
	if msg := <-got; !bytes.Contains(msg, []byte("epub+zip")) {
		t.Errorf("the second try should send the issue: %.300s", msg)
	}
	addr, got = fakeSMTP(t, 3)
	m.Host = addr
	testPaper(t).sendWithRetry(context.Background(), m, time.Millisecond)
	if msg := <-got; !bytes.Contains(msg, []byte("To: me@example.com")) || !bytes.Contains(msg, []byte("Morning paper failed")) {
		t.Errorf("want a failure notice: %.300s", msg)
	}
}

func TestNextRun(t *testing.T) {
	la, _ := time.LoadLocation("America/Los_Angeles")
	for in, want := range map[string]string{
		"2026-12-28 18:23": "2026-12-29 06:00 PST",
		"2026-12-29 05:59": "2026-12-29 06:00 PST",
		"2026-12-29 06:00": "2026-12-30 06:00 PST",
		"2027-03-13 07:00": "2027-03-14 06:00 PDT", // clocks go forward
		"2027-11-06 07:00": "2027-11-07 06:00 PST", // clocks go back
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", in, la)
		if err != nil {
			t.Fatal(err)
		}
		if got := nextRun(now, 6, 0).Format("2006-01-02 15:04 MST"); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, la)
	if missed(nil, now, 6, 0) || !missed(History{{Date: "2026-12-28"}}, now, 6, 0) || missed(History{{Date: "2026-12-29"}}, now, 6, 0) || missed(History{{Date: "2026-12-28"}}, now, 9, 0) {
		t.Error("missed is wrong")
	}
}

func TestMailerFromEnv(t *testing.T) {
	t.Setenv("SMTP_USER", "me@example.com")
	t.Setenv("SMTP_PASSWORD", "abcd efgh")
	t.Setenv("KINDLE_EMAIL", "a@kindle.com, b@kindle.com")
	m, err := mailerFromEnv()
	if err != nil || m.Password != "abcdefgh" || len(m.Kindle) != 2 || m.Host != "smtp.gmail.com:587" {
		t.Errorf("%+v %v", m, err)
	}
	t.Setenv("KINDLE_EMAIL", "")
	if _, err := mailerFromEnv(); err == nil || !strings.Contains(err.Error(), "KINDLE_EMAIL") || strings.Contains(err.Error(), "abcd") {
		t.Errorf("got %v", err)
	}
}
