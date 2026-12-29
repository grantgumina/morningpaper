package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Sent is one line of the log of what went to the Kindle. Stories holds story
// keys, so that a later issue doesn't repeat them.
type Sent struct {
	Date    string    `json:"date"`
	At      time.Time `json:"at"`
	File    string    `json:"file"`
	Titles  []string  `json:"titles"`
	Stories []string  `json:"stories"`
}

type History []Sent

func historyPath(out string) string { return filepath.Join(out, "sent.json") }

func loadHistory(out string) (History, error) {
	b, err := os.ReadFile(historyPath(out))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h History
	if err := json.Unmarshal(b, &h); err != nil {
		return nil, fmt.Errorf("%s: %w", historyPath(out), err)
	}
	return h, nil
}

func (h History) sentOn(date string) bool {
	for _, s := range h {
		if s.Date == date {
			return true
		}
	}
	return false
}

func (h History) stories() map[string]bool {
	m := map[string]bool{}
	for _, s := range h {
		for _, k := range s.Stories {
			m[k] = true
		}
	}
	return m
}

// App is what a run needs to know.
type App struct {
	cfgPath, out string
	private      bool
}

// sendIssue builds today's issue, mails it and writes it to the log.
func (p App) sendIssue(ctx context.Context, m *Mailer, now time.Time, again bool) error {
	cfg, loc, err := settings(p.cfgPath)
	if err != nil {
		return err
	}
	now = now.In(loc)
	h, err := loadHistory(p.out)
	if err != nil {
		return err
	}
	if h.sentOn(now.Format("2006-01-02")) && !again {
		return errAlreadySent
	}
	path, arts, err := build(ctx, cfg, p.out, p.private, now)
	if err != nil {
		return err
	}
	book, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	subject := cfg.Title + ", " + now.Format("January 2, 2006")
	if err := m.send(m.Kindle, m.message(m.Kindle, subject, subject, filepath.Base(path), book)); err != nil {
		return fmt.Errorf("sending: %w", err)
	}
	s := Sent{Date: now.Format("2006-01-02"), At: time.Now().UTC(), File: filepath.Base(path)}
	for _, a := range arts {
		if a.digest == nil {
			s.Titles = append(s.Titles, a.Title)
			s.Stories = append(s.Stories, storyKey(a.URL))
		}
		for _, d := range a.digest {
			s.Stories = append(s.Stories, storyKey(d.URL))
		}
	}
	b, err := json.MarshalIndent(append(h, s), "", "  ")
	if err == nil {
		err = writeFile(historyPath(p.out), b)
	}
	if err != nil {
		// The mail is out, so this must not look like a failed send and be retried.
		log.Printf("sent, but the log could not be written: %v", err)
		return nil
	}
	log.Printf("sent %s to %d address(es), %d articles, %.1f MB", s.File, len(m.Kindle), len(s.Titles), float64(len(book))/(1<<20))
	return nil
}

// nextRun is the first send time after now, in the config's time zone. Going
// through time.Date keeps the hour right when the clocks change.
func nextRun(now time.Time, hour, minute int) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !t.After(now) {
		t = time.Date(now.Year(), now.Month(), now.Day()+1, hour, minute, 0, 0, now.Location())
	}
	return t
}

// missed reports whether today's issue should already have gone out. A new
// install, with nothing in the log, waits for its first morning instead.
func missed(h History, now time.Time, hour, minute int) bool {
	due := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	return len(h) > 0 && !now.Before(due) && !h.sentOn(now.Format("2006-01-02"))
}

// serve sends an issue every day until ctx ends.
func (p App) serve(ctx context.Context, m *Mailer) error {
	cfg, loc, err := settings(p.cfgPath)
	if err != nil {
		return err
	}
	at, _ := time.Parse("15:04", cfg.SendAt)
	h, err := loadHistory(p.out)
	if err != nil {
		return err
	}
	if missed(h, time.Now().In(loc), at.Hour(), at.Minute()) {
		log.Print("today's issue was missed, sending it now")
		p.sendWithRetry(ctx, m, 10*time.Minute)
	}
	for ctx.Err() == nil {
		next := nextRun(time.Now().In(loc), at.Hour(), at.Minute())
		log.Printf("next issue: %s", next.Format("Monday, January 2 at 15:04 MST"))
		// Short waits, because one long timer drifts when the machine sleeps.
		for ctx.Err() == nil && time.Now().Before(next) {
			wait(ctx, min(time.Minute, time.Until(next)))
		}
		if ctx.Err() == nil {
			p.sendWithRetry(ctx, m, 10*time.Minute)
		}
	}
	return nil
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// sendWithRetry tries three times, then mails the sender what went wrong.
func (p App) sendWithRetry(ctx context.Context, m *Mailer, pause time.Duration) {
	var err error
	for try := 1; try <= 3 && ctx.Err() == nil; try++ {
		if try > 1 {
			wait(ctx, pause)
		}
		if err = p.sendIssue(ctx, m, time.Now(), false); err == nil || errors.Is(err, errAlreadySent) {
			return
		}
		log.Printf("try %d of 3 failed: %v", try, err)
	}
	if ctx.Err() != nil {
		return
	}
	note := m.message([]string{m.User}, "Morning paper failed", "Today's paper was not sent.\n\n"+err.Error()+"\n", "", nil)
	if err := m.send([]string{m.User}, note); err != nil {
		log.Printf("the failure notice could not be sent either: %v", err)
	}
}
