package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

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

// archiveToday uses a headless browser to submit a URL to archive.today.
// This bypasses the JavaScript challenges and cookie checks that block raw HTTP requests.
func archiveToday(ctx context.Context, targetURL string) (string, error) {
	// 1. Launch Browser
	l := launcher.New().
		Bin("/usr/bin/chromium").
		Headless(true).
		Set("no-sandbox").
		Set("disable-gpu").
		Set("disable-dev-shm-usage").
		Set("disable-setuid-sandbox")

	u, err := l.Launch()
	if err != nil {
		return "", fmt.Errorf("launching browser: %w", err)
	}

	browser := rod.New().ControlURL(u).MustConnect()
	defer browser.MustClose()

	// 2. Create a Page with a Timeout
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		return "", fmt.Errorf("creating page: %w", err)
	}

	page = page.Timeout(30 * time.Second)

	// 3. Navigate to archive.today
	if err := page.Navigate("https://archive.today"); err != nil {
		return "", fmt.Errorf("navigating to archive.today: %w", err)
	}

	// WaitStable now requires a duration argument
	if err := page.WaitStable(time.Second); err != nil {
		return "", fmt.Errorf("waiting for page stability: %w", err)
	}

	// 4. Fill the Form
	input, err := page.Element("input[name=url]")
	if err != nil {
		return "", fmt.Errorf("could not find URL input: %w", err)
	}

	input.MustInput("")
	if err := input.Input(targetURL); err != nil {
		return "", fmt.Errorf("inputting URL: %w", err)
	}

	// 5. Submit the Form
	submit, err := page.Element("input[type=submit]")
	if err != nil {
		submit, err = page.Element("button[type=submit]")
		if err != nil {
			return "", fmt.Errorf("could not find submit button: %w", err)
		}
	}

	// WaitNavigation requires the event name and returns a func to call *after* the click
	wait := page.WaitNavigation(proto.PageLifecycleEventNameNetworkIdle)

	if err := submit.Click(proto.InputMouseButtonLeft, 1); err != nil {
		return "", fmt.Errorf("clicking submit: %w", err)
	}

	// Trigger the wait for the redirect/navigation to complete
	wait()

	// Give it a brief moment to settle after the redirect
	time.Sleep(2 * time.Second)

	finalURL := page.MustInfo().URL

	// 6. Verify we actually got an archive link
	if !strings.Contains(finalURL, "archive.today/") && !strings.Contains(finalURL, "archive.ph/") && !strings.Contains(finalURL, "archive.is/") {
		body, _ := page.HTML()
		if strings.Contains(strings.ToLower(body), "captcha") || strings.Contains(strings.ToLower(body), "cloudflare") || strings.Contains(strings.ToLower(body), "challenge") {
			return "", fmt.Errorf("archive.today blocked the request (CAPTCHA/Cloudflare protection)")
		}
		return "", fmt.Errorf("submission failed, final URL: %s", finalURL)
	}

	return finalURL, nil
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
