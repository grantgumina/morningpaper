package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

// MailFeed picks out a newsletter that arrives by email. Only messages that
// match it are ever downloaded.
type MailFeed struct {
	From    string `json:"from"`    // the exact sender address
	Subject string `json:"subject"` // the subject must start with this; it is cut from the headline
	Skip    string `json:"skip"`    // subjects that start with this are left out
}

// Mail reads a newsletter from the mailbox that the paper is sent from, with the
// same app password. The mailbox is opened read-only, so nothing in it changes.
func (f *Fetcher) Mail(ctx context.Context, section string, feed Feed, oldest time.Time) ([]Story, error) {
	host := strings.TrimSpace(os.Getenv("IMAP_HOST"))
	if host == "" {
		host = "imap.gmail.com:993"
	}
	user := strings.TrimSpace(os.Getenv("SMTP_USER"))
	password := strings.ReplaceAll(os.Getenv("SMTP_PASSWORD"), " ", "")
	if user == "" || password == "" {
		return nil, errors.New("SMTP_USER and SMTP_PASSWORD are needed to read the mailbox")
	}
	c, err := client.DialWithDialerTLS(&net.Dialer{Timeout: 30 * time.Second}, host, nil)
	if err != nil {
		return nil, err
	}
	c.Timeout = time.Minute
	defer context.AfterFunc(ctx, func() { c.Terminate() })()
	defer c.Logout()
	if err := c.Login(user, password); err != nil {
		return nil, fmt.Errorf("mailbox sign-in failed: %w", err)
	}
	return newsletters(c, section, feed, oldest)
}

// newsletters returns the matching messages as stories, newest first.
func newsletters(c *client.Client, section string, feed Feed, oldest time.Time) ([]Story, error) {
	names, err := folders(c)
	if err != nil {
		return nil, err
	}
	var out []Story
	for _, name := range names {
		if _, err := c.Select(name, true); err != nil {
			return nil, err
		}
		want := imap.NewSearchCriteria()
		want.Since = oldest
		want.Header.Set("From", feed.Mail.From)
		if feed.Mail.Subject != "" {
			want.Header.Set("Subject", feed.Mail.Subject)
		}
		ids, err := c.UidSearch(want)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			continue
		}
		set := new(imap.SeqSet)
		set.AddNum(ids...)
		body := &imap.BodySectionName{Peek: true} // Peek leaves messages unread
		msgs, done := make(chan *imap.Message, 10), make(chan error, 1)
		go func() { done <- c.UidFetch(set, []imap.FetchItem{body.FetchItem()}, msgs) }()
		for m := range msgs {
			r := m.GetBody(body)
			if r == nil {
				continue
			}
			s, ok, err := newsletter(r, *feed.Mail)
			if err != nil {
				log.Printf("skipped a message from %s: %v", feed.Name, err)
			}
			if ok && !s.Published.Before(oldest) {
				s.Section, s.Source = section, feed.Name
				out = append(out, s)
			}
		}
		if err := <-done; err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b Story) int { return b.Published.Compare(a.Published) })
	return out, nil
}

// folders lists where to look: all mail and the trash where the server marks
// them, as Gmail does, or else the inbox. Newsletters are often binned unread.
func folders(c *client.Client) ([]string, error) {
	infos, done := make(chan *imap.MailboxInfo, 10), make(chan error, 1)
	go func() { done <- c.List("", "*", infos) }()
	var names []string
	for i := range infos {
		if slices.Contains(i.Attributes, imap.AllAttr) || slices.Contains(i.Attributes, imap.TrashAttr) {
			names = append(names, i.Name)
		}
	}
	if len(names) == 0 {
		names = []string{"INBOX"}
	}
	return names, <-done
}

// newsletter turns one message into a story. ok is false if it isn't wanted.
func newsletter(r io.Reader, want MailFeed) (s Story, ok bool, err error) {
	m, err := mail.CreateReader(r)
	if err != nil {
		return s, false, err
	}
	from, err := m.Header.AddressList("From")
	if err != nil || len(from) != 1 || !strings.EqualFold(from[0].Address, want.From) {
		return s, false, err
	}
	subject, err := m.Header.Subject()
	if err != nil {
		return s, false, err
	}
	title, found := strings.CutPrefix(cleanText(subject), want.Subject)
	if title = strings.TrimSpace(title); !found || title == "" || want.Skip != "" && strings.HasPrefix(cleanText(subject), want.Skip) {
		return s, false, nil
	}
	// Anyone can write any sender on a mail. The receiving server puts its own
	// verdict on top, so only the first of these headers counts.
	if !strings.Contains(m.Header.Get("Authentication-Results"), "dmarc=pass") {
		return s, false, fmt.Errorf("%q: the sender could not be verified", title)
	}
	s.Title, s.FeedOnly = title, true
	if s.Published, err = m.Header.Date(); err != nil {
		return s, false, err
	}
	for {
		p, err := m.NextPart()
		if err == io.EOF {
			return s, false, fmt.Errorf("%q: no HTML text", title)
		}
		if err != nil {
			return s, false, err
		}
		h, inline := p.Header.(*mail.InlineHeader)
		if !inline {
			continue
		}
		if t, _, _ := h.ContentType(); t != "text/html" {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(p.Body, maxBody))
		if err != nil {
			return s, false, err
		}
		doc, err := html.Parse(bytes.NewReader(b))
		if err != nil {
			return s, false, err
		}
		s.URL = webCopy(doc)
		if s.URL == "" { // still needed, to remember that the issue was sent
			id, _ := m.Header.MessageID()
			s.URL = "https://mail.google.com/mail/#search/" + url.QueryEscape("rfc822msgid:"+id)
		}
		s.FeedHTML = letter(doc, title)
		return s, true, nil
	}
}

var webLink = regexp.MustCompile(`(?i)^(read|view)( this email)? (in|on|online)\b.*$|^view online$`)
var mailFooter = regexp.MustCompile(`(?i)^(follow us|you received this message because .*|unsubscribe\b.*)$`)

// webCopy finds the message's "Read in browser" link.
func webCopy(n *html.Node) string {
	if n.Type == html.ElementNode && n.Data == "a" && webLink.MatchString(cleanText(textOf(n))) {
		return safeURL(strings.TrimSpace(attr(n, "href")))
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if u := webCopy(k); u != "" {
			return u
		}
	}
	return ""
}

// letter returns the text of a newsletter: what comes after its "Read in
// browser" line and before its footer, which holds personal unsubscribe links.
func letter(doc *html.Node, title string) string {
	unwrap(doc)
	body, _ := Clean(doc, nil, title)
	lines := strings.SplitAfter(body, "\n")
	start, end := 0, len(lines)
	for i, l := range lines {
		text := cleanText(tagRE.ReplaceAllString(l, " "))
		if i < 10 && webLink.MatchString(text) {
			start = i + 1
		}
		if i > start && mailFooter.MatchString(text) {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "")
}

// unwrap turns the tables that emails use for layout into plain blocks, so that
// the paragraphs inside them survive, and removes the hidden parts.
func unwrap(n *html.Node) {
	for k := n.FirstChild; k != nil; {
		next := k.NextSibling
		if strings.Contains(strings.ReplaceAll(strings.ToLower(attr(k, "style")), " ", ""), "display:none") {
			n.RemoveChild(k)
		} else {
			switch k.Data {
			case "table", "thead", "tbody", "tfoot", "tr", "td", "th":
				if k.Type == html.ElementNode {
					k.Data = "div"
				}
			}
			unwrap(k)
		}
		k = next
	}
}
