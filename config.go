package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

type Feed struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// FeedOnly prints the text the feed carries and never opens the story's page,
	// for sites that publish full stories in their feed but turn bots away.
	FeedOnly bool `json:"feed_only"`
}

// Link is a single story to print, for pages that no feed carries any more.
// Date (YYYY-MM-DD) picks the archived copy closest to that day.
type Link struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Date  string `json:"date"`
}

// config.go
type Section struct {
	Name  string `json:"name"`
	Feeds []Feed `json:"feeds"`
	Links []Link `json:"links"`
	// Headlines, if set, prints this many headlines with their summaries on one
	// page instead of whole articles. It suits sites that need a subscription.
	Headlines int `json:"headlines"`
	// ArchiveHeadlines, if true, attempts to archive the headline URLs on archive.today
	// and fetch the full text from the archived copy, bypassing paywalls.
	ArchiveHeadlines bool `json:"archive_headlines"`
}

type Config struct {
	Title      string `json:"title"`
	Articles   int    `json:"articles"`
	MinWords   int    `json:"min_words"`
	MaxAgeDays int    `json:"max_age_days"`
	Timezone   string `json:"timezone"`
	// PreferArchived prints the archived copy closest to publication when one exists.
	PreferArchived bool      `json:"prefer_archived"`
	SendAt         string    `json:"send_at"`  // daily send time, 24-hour clock
	Pictures       bool      `json:"pictures"` // print pictures, in grayscale
	Sections       []Section `json:"sections"`
}

func loadConfig(path string) (Config, error) {
	c := Config{Title: "Morning Paper", Articles: 10, MinWords: 300, MaxAgeDays: 7, Pictures: true, SendAt: "06:00", Timezone: "America/Los_Angeles"}
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if len(c.Sections) == 0 || c.Articles < 1 {
		return c, fmt.Errorf("%s: need at least one section and one article", path)
	}
	if _, err := time.Parse("15:04", c.SendAt); err != nil {
		return c, fmt.Errorf("%s: send_at must look like 06:00", path)
	}
	for _, s := range c.Sections {
		for _, l := range s.Links {
			if u := safeURL(l.URL); u == "" || l.Title == "" {
				return c, fmt.Errorf("%s: link %q needs a title and a web address", path, l.URL)
			}
			if _, err := l.when(); err != nil {
				return c, fmt.Errorf("%s: %s: date must look like 2015-06-30", path, l.Title)
			}
		}
	}
	return c, nil
}

func (l Link) when() (time.Time, error) {
	if l.Date == "" {
		return time.Time{}, nil
	}
	return time.Parse("2006-01-02", l.Date)
}
