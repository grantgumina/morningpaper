package main

import (
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/server"
)

func testLetter(from, subject, auth string, date time.Time) string {
	return fmt.Sprintf("Authentication-Results: mx.google.com; %s\r\nFrom: Writer <%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <1@x>\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n"+
		"--b\r\nContent-Type: text/plain\r\n\r\nplain\r\n--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n"+
		`<div style="display: none">preheader</div><table><tr><td><a href="https://example.com/issue">Read in browser</a></td></tr>
<tr><td><h3>Part one</h3><p>First paragraph.</p><p>Second <b>paragraph</b>.</p></td></tr>
<tr><td><p>Follow Us</p><p><a href="https://example.com/unsub?email=me">Unsubscribe</a></p></td></tr></table>`+"\r\n--b--\r\n",
		auth, from, subject, date.Format(time.RFC1123Z))
}

func TestNewsletters(t *testing.T) {
	be := memory.New()
	u, _ := be.Login(nil, "username", "password")
	box, _ := u.GetMailbox("INBOX")
	now := time.Now().Truncate(time.Second)
	add := func(from, subject, auth string, age time.Duration) {
		msg := testLetter(from, subject, auth, now.Add(-age))
		if err := box.CreateMessage(nil, now.Add(-age), bytes.NewBufferString(msg)); err != nil {
			t.Fatal(err)
		}
	}
	const pass = "dmarc=pass header.from=example.com"
	add("w@example.com", "Letter: Older", pass, 48*time.Hour)
	add("w@example.com", "Letter: Newer", pass, time.Hour)
	add("w@example.com", "Letter: Podcast: Talk", pass, time.Hour)
	add("w@example.com", "Letter: Forged", "dmarc=fail", time.Hour)
	add("other-w@example.com", "Letter: Someone else", pass, time.Hour)
	add("w@example.com", "Your account", pass, time.Hour)
	add("w@example.com", "Letter: Ancient", pass, 30*24*time.Hour)

	srv := server.New(be)
	srv.AllowInsecureAuth = true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	defer srv.Close()
	c, err := client.Dial(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Logout()
	if err := c.Login("username", "password"); err != nil {
		t.Fatal(err)
	}
	feed := Feed{Name: "Letter", Mail: &MailFeed{From: "w@example.com", Subject: "Letter:", Skip: "Letter: Podcast"}}
	st, err := newsletters(c, "S", feed, now.AddDate(0, 0, -14))
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, s := range st {
		titles = append(titles, s.Title)
	}
	if got := strings.Join(titles, ","); got != "Newer,Older" {
		t.Fatalf("got %q", got)
	}
	s := st[0]
	if s.URL != "https://example.com/issue" || s.Source != "Letter" || !s.FeedOnly {
		t.Errorf("story %+v", s)
	}
	a, err := NewFetcher(false).Article(t.Context(), s, 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := "<h3>Part one</h3>\n<p>First paragraph.</p>\n<p>Second <strong>paragraph</strong>.</p>\n"; a.Body != want {
		t.Errorf("body %q", a.Body)
	}
}
