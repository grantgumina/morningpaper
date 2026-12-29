package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Archived copies come from the Wayback Machine, which has a public lookup API.
// They are used for pages that were taken down, and for a fixed version of
// pages that anyone can read. They are never used to get past a paywall or a
// refusal: a page marked subscriber-only stays a preview.

var waybackAPI = "https://archive.org/wayback/available"

type httpError int

func (e httpError) Error() string { return fmt.Sprintf("HTTP %d", int(e)) }

// gone reports whether a page no longer exists, as opposed to being refused.
func gone(err error) bool {
	var h httpError
	if errors.As(err, &h) {
		return h == 404 || h == 410
	}
	var d *net.DNSError
	return errors.As(err, &d) && d.IsNotFound
}

// archiveToday attempts to submit a URL to archive.today (also known as archive.is/archive.ph) 
// and returns the archived URL. 
// Note: archive.today employs anti-bot measures (e.g., Cloudflare, CAPTCHA).
// This function attempts a standard HTTP submission, but may fail if those measures block it.
func archiveToday(ctx context.Context, targetURL string) (string, error) {
	client := &http.Client{
		Timeout: 20 * time.Second,
	}

	// Step 1: Get a submitid from the archive.today front page
	req, err := http.NewRequestWithContext(ctx, "GET", "https://archive.today", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.5")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetching archive.today front page: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		return "", err
	}

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("archive.today front page returned status %d", resp.StatusCode)
	}

	// Extract submitid from the HTML
	re := regexp.MustCompile(`name="submitid"\s+value="([^"]+)"`)
	matches := re.FindSubmatch(body)
	var submitID string
	if len(matches) > 1 {
		submitID = string(matches[1])
	} else {
		re2 := regexp.MustCompile(`submitid[:=]\s*['"]([^'"]+)['"]`)
		matches2 := re2.FindSubmatch(body)
		if len(matches2) > 1 {
			submitID = string(matches2[1])
		}
	}

	if submitID == "" {
		return "", fmt.Errorf("could not find submitid on archive.today (possible CAPTCHA or layout change)")
	}

	// Step 2: Submit the URL
	data := url.Values{}
	data.Set("submitid", submitID)
	data.Set("url", targetURL)

	req, err = http.NewRequestWithContext(ctx, "POST", "https://archive.today/submit/", strings.NewReader(data.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://archive.today/")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")

	resp, err = client.Do(req)
	if err != nil {
		return "", fmt.Errorf("submitting to archive.today: %w", err)
	}
	defer resp.Body.Close()

	// Check for redirect (already archived or immediate success)
	if resp.StatusCode == 302 || resp.StatusCode == 301 || resp.StatusCode == 307 || resp.StatusCode == 308 {
		loc := resp.Header.Get("Location")
		if loc != "" {
			if strings.HasPrefix(loc, "http://") {
				loc = "https://" + strings.TrimPrefix(loc, "http://")
			}
			return loc, nil
		}
	}

	body, err = io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		return "", err
	}

	bodyStr := string(body)

	// Check for CAPTCHA or Cloudflare block
	if strings.Contains(bodyStr, "captcha") || strings.Contains(bodyStr, "Cloudflare") || strings.Contains(bodyStr, "challenge") {
		return "", fmt.Errorf("archive.today blocked the request (CAPTCHA/Cloudflare protection)")
	}

	// Parse the response to find the archived URL (often in a JS redirect)
	reLoc := regexp.MustCompile(`window\.location\s*=\s*['"]([^'"]+)['"]`)
	matchesLoc := reLoc.FindSubmatch(body)
	if len(matchesLoc) > 1 {
		archivedURL := string(matchesLoc[1])
		if strings.HasPrefix(archivedURL, "http://") {
			archivedURL = "https://" + strings.TrimPrefix(archivedURL, "http://")
		}
		return archivedURL, nil
	}

	// Fallback: check for an input field with the ID
	reID := regexp.MustCompile(`<input[^>]+name="id"[^>]+value="([^"]+)"`)
	matchesID := reID.FindSubmatch(body)
	if len(matchesID) > 1 {
		return "https://archive.today/" + string(matchesID[1]), nil
	}

	if strings.Contains(bodyStr, "Recent captures") || strings.Contains(bodyStr, "is being saved") {
		return "", fmt.Errorf("archive.today queued the request or failed to capture immediately")
	}

	return "", fmt.Errorf("could not parse archived URL from archive.today response")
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
