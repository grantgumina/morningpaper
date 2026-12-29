package main

import (
	"fmt"
	"strings"
	"time"
)

const headlineAge = 48 * time.Hour

// headlines makes one page from the first stories of a section, grouped by feed.
func headlines(s Section, stories []Story) Article {
	stories = stories[:min(len(stories), s.Headlines)]
	a := Article{Story: Story{Section: s.Name, Title: s.Name + " headlines"}, digest: stories}
	var b strings.Builder
	var names []string
	for _, feed := range s.Feeds {
		first := true
		for _, h := range stories {
			if h.Source != feed.Name {
				continue
			}
			if first {
				first = false
				names = append(names, feed.Name)
				b.WriteString("<h2>" + esc(feed.Name) + "</h2>\n")
			}
			title := esc(h.Title)
			if u := safeURL(h.URL); u != "" {
				title = `<a href="` + esc(u) + `">` + title + "</a>"
			}
			fmt.Fprintf(&b, "<p class=\"item\">%s</p>\n", title)
			if h.Summary != "" && h.Summary != h.Title {
				fmt.Fprintf(&b, "<p class=\"sub\">%s</p>\n", esc(shorten(h.Summary, 400)))
			}
			a.Words += len(strings.Fields(h.Title + " " + h.Summary))
		}
	}
	a.Body, a.Source = b.String(), strings.Join(names, ", ")
	return a
}
