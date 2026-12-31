package main

import (
	"strings"
	"testing"
	"time"
)

func TestArticlePageNamesItsSource(t *testing.T) {
	for _, source := range []string{"Blocks and Files", "example.com", "Q&A Weekly"} {
		a := Article{Story: Story{Section: "Hacker News", Source: source, Title: "A story"}, Byline: "Ann Author", Body: "<p>Text</p>"}
		p := articlePage(a, time.UTC)
		if want := `<p class="source">From ` + esc(source) + `</p>`; strings.Count(p, want) != 1 {
			t.Errorf("article page should say %q once:\n%s", want, p)
		}
		if err := wellFormed(p); err != nil {
			t.Error(err)
		}
	}
}
