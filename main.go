// Command morningpaper turns a list of feeds into an EPUB newspaper for Kindle.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"
)

func main() {
	log.SetFlags(0)
	cfgPath := flag.String("config", "feeds.json", "feeds file")
	out := flag.String("out", "issues", "folder for finished issues")
	private := flag.Bool("allow-private", false, "allow private network addresses (needed behind a local proxy)")
	send := flag.Bool("send", false, "build today's issue and mail it to the Kindle now")
	again := flag.Bool("again", false, "with -send, send even if today's issue already went out")
	serve := flag.Bool("serve", false, "stay running and mail an issue every day at send_at")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := start(ctx, App{*cfgPath, *out, *private}, *send, *again, *serve); err != nil {
		log.Println("error:", err)
		os.Exit(1)
	}
}

func start(ctx context.Context, p App, send, again, serve bool) error {
	if !send && !serve {
		path, err := run(ctx, p.cfgPath, p.out, p.private, time.Now())
		if err == nil {
			fmt.Println(path)
		}
		return err
	}
	m, err := mailerFromEnv()
	if err != nil {
		return err
	}
	if serve {
		log.SetFlags(log.LstdFlags)
		return p.serve(ctx, m)
	}
	return p.sendIssue(ctx, m, time.Now(), again)
}

func run(ctx context.Context, cfgPath, out string, private bool, now time.Time) (string, error) {
	cfg, loc, err := settings(cfgPath)
	if err != nil {
		return "", err
	}
	path, _, err := build(ctx, cfg, out, private, now.In(loc))
	return path, err
}

func settings(cfgPath string) (Config, *time.Location, error) {
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		return cfg, nil, err
	}
	loc, err := time.LoadLocation(cfg.Timezone)
	return cfg, loc, err
}

// build writes today's issue, leaving out stories that were already sent.
func build(ctx context.Context, cfg Config, out string, private bool, now time.Time) (string, []Article, error) {
	h, err := loadHistory(out)
	if err != nil {
		return "", nil, err
	}
	f := NewFetcher(private)
	f.sent = h.stories()
	f.preferArchived = cfg.PreferArchived
	f.pictures = cfg.Pictures
	papers := f.papers(ctx, filepath.Join(out, papersFolder)) // first, so their pictures always fit
	arts := collect(ctx, f, cfg, f.queues(ctx, cfg, now))
	if need := min(3, cfg.Articles); len(arts) < need {
		return "", nil, fmt.Errorf("only %d usable articles, need at least %d", len(arts), need)
	}
	arts = append(papers, arts...)
	book, err := buildEPUB(cfg.Title, now, arts)
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(out, now.Format("2006-01-02")+".epub")
	return path, arts, writeFile(path, book)
}

// queues reads every feed at once and returns one list of stories per section,
// alternating between that section's feeds. A failed feed is only logged.
func (f *Fetcher) queues(ctx context.Context, cfg Config, now time.Time) [][]Story {
	oldest := now.AddDate(0, 0, -cfg.MaxAgeDays)
	got := make([][][]Story, len(cfg.Sections))
	var wg sync.WaitGroup
	for i, s := range cfg.Sections {
		got[i] = make([][]Story, len(s.Feeds))
		for j, feed := range s.Feeds {
			wg.Go(func() {
				st, err := f.Feed(ctx, s.Name, feed, oldest)
				if err != nil {
					log.Printf("feed failed: %s: %v", feed.Name, err)
					return
				}
				log.Printf("feed: %s: %d recent stories", feed.Name, len(st))
				got[i][j] = st
			})
		}
	}
	wg.Wait()
	seen := map[string]bool{}
	qs := make([][]Story, len(got))
	for i, feeds := range got {
		for _, l := range cfg.Sections[i].Links {
			when, _ := l.when()
			u, _ := url.Parse(l.URL)
			feeds = append(feeds, []Story{{Section: cfg.Sections[i].Name, Source: strings.TrimPrefix(u.Hostname(), "www."), Title: cleanText(l.Title), URL: l.URL, Wanted: when}})
		}
		for _, s := range interleave(feeds) {
			if k := storyKey(s.URL); !seen[k] && !f.sent[k] {
				seen[k] = true
				qs[i] = append(qs[i], s)
			}
		}
	}
	return qs
}

// collect fills the paper. New stories from favorite feeds go in first, one feed
// at a time in turn, up to FavoritesPerDay each. Then it takes one story from each
// section in turn until the paper is full. When a story can't be used, the next
// one in the same feed or section takes its place.
func collect(ctx context.Context, f *Fetcher, cfg Config, qs [][]Story) []Article {
	bySection := make([][]Article, len(qs))
	n := 0
	// take adds the first usable story of q to section i and returns the rest.
	take := func(i int, q []Story) (rest []Story, ok bool) {
		for len(q) > 0 && n < cfg.Articles {
			s := q[0]
			q = q[1:]
			a, err := f.Article(ctx, s, cfg.MinWords)
			if err != nil {
				log.Printf("skipped: %s: %v", s.Title, err)
				continue
			}
			from := ""
			if !a.Archived.IsZero() {
				from = ", archived " + a.Archived.Format("2006-01-02")
			}
			log.Printf("kept: [%s] %s (%d words, %d pictures, %d left out%s)", s.Section, s.Title, a.Words, len(a.Pics), a.LeftOut, from)
			bySection[i] = append(bySection[i], a)
			n++
			return q, true
		}
		return q, false
	}

	type favorite struct {
		section int
		stories []Story
	}
	var favs []*favorite
	others := make([][]Story, len(qs))
	for i, q := range qs {
		bySource := map[string]*favorite{}
		for _, s := range q {
			if !s.Favorite {
				others[i] = append(others[i], s)
				continue
			}
			if bySource[s.Source] == nil {
				bySource[s.Source] = &favorite{section: i}
				favs = append(favs, bySource[s.Source])
			}
			bySource[s.Source].stories = append(bySource[s.Source].stories, s)
		}
	}
	for range cfg.FavoritesPerDay {
		for _, v := range favs {
			v.stories, _ = take(v.section, v.stories)
		}
	}
	for progress := true; progress && n < cfg.Articles; {
		progress = false
		for i := range others {
			var ok bool
			others[i], ok = take(i, others[i])
			progress = progress || ok
		}
	}
	var out []Article
	for _, as := range bySection {
		out = append(out, as...)
	}
	return out
}

func interleave(lists [][]Story) []Story {
	var out []Story
	for i := 0; ; i++ {
		any := false
		for _, l := range lists {
			if i < len(l) {
				out = append(out, l[i])
				any = true
			}
		}
		if !any {
			return out
		}
	}
}

// storyKey spots the same link with a different scheme, www or tracking tags.
func storyKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for k := range q {
		if strings.HasPrefix(k, "utm_") || k == "ref" {
			q.Del(k)
		}
	}
	return strings.TrimPrefix(strings.ToLower(u.Host), "www.") + strings.TrimSuffix(u.Path, "/") + "?" + q.Encode()
}
