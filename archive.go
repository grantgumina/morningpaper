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
