package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fakeClaude answers like the Messages API: first with picks, then with summaries.
func fakeClaude(t *testing.T, picks, summaries string, status int) *[]string {
	t.Helper()
	asked := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*asked = append(*asked, string(b))
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("the key was not sent")
		}
		w.Header().Set("Content-Type", "application/json")
		if status != 200 {
			w.WriteHeader(status)
			fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		text := picks
		if len(*asked) > 1 {
			text = summaries
		}
		q, _ := json.Marshal(text)
		fmt.Fprintf(w, `{"id":"m","type":"message","role":"assistant","model":"x","content":[{"type":"thinking","thinking":"","signature":"s"},{"type":"text","text":%s}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`, q)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	return asked
}

func titles(arts []Article) string {
	var out []string
	for _, a := range arts {
		out = append(out, a.Title)
	}
	return strings.Join(out, "|")
}

func buildTest(t *testing.T, p App) []Article {
	t.Helper()
	cfg, _, err := settings(p.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	_, arts, err := build(t.Context(), cfg, p.out, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return arts
}

func TestEditor(t *testing.T) {
	// 99 doesn't exist and 5 is repeated; both are dropped.
	asked := fakeClaude(t, `{"picks":[{"number":5,"reason":"r"},{"number":99,"reason":"r"},{"number":5,"reason":"r"},{"number":2,"reason":"r"},{"number":4,"reason":"r"},{"number":1,"reason":"r"}]}`,
		`{"summaries":[{"number":1,"summary":"First <b>&</b> best. Two."},{"number":9,"summary":"x"}]}`, 200)
	p := testPaper(t)
	os.WriteFile(filepath.Join(filepath.Dir(p.cfgPath), "interests.md"), []byte("tandem unicycles"), 0o644)
	arts := buildTest(t, p)
	if got := titles(arts); got != "Story 4|Story 1|Story 3" {
		t.Errorf("got %s", got)
	}
	if arts[0].Excerpt != "First <b>&</b> best. Two." {
		t.Errorf("summary %q", arts[0].Excerpt)
	}
	if len(*asked) != 2 || !strings.Contains((*asked)[0], "tandem unicycles") || !strings.Contains((*asked)[1], "Words in a test story") {
		t.Errorf("requests: %.2000s", *asked)
	}
}

func TestEditorFallsBackToFeedOrder(t *testing.T) {
	const feedOrder = "Story 0|Story 1|Story 2"
	t.Run("no key", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "")
		if got := titles(buildTest(t, testPaper(t))); got != feedOrder {
			t.Errorf("got %s", got)
		}
	})
	t.Run("refused key", func(t *testing.T) {
		fakeClaude(t, "", "", 401)
		if got := titles(buildTest(t, testPaper(t))); got != feedOrder {
			t.Errorf("got %s", got)
		}
	})
	t.Run("broken answer", func(t *testing.T) {
		fakeClaude(t, `{"picks":[{"num`, "", 200)
		if got := titles(buildTest(t, testPaper(t))); got != feedOrder {
			t.Errorf("got %s", got)
		}
	})
	t.Run("broken summaries keep the choice", func(t *testing.T) {
		fakeClaude(t, `{"picks":[{"number":3,"reason":""},{"number":2,"reason":""},{"number":1,"reason":""}]}`, "nope", 200)
		if got := titles(buildTest(t, testPaper(t))); got != "Story 2|Story 1|Story 0" {
			t.Errorf("got %s", got)
		}
	})
}

func TestReadInterests(t *testing.T) {
	dir := t.TempDir() // Docker leaves a folder when the mounted file is missing
	if readInterests(dir) != defaultInterests || readInterests(filepath.Join(dir, "none")) != defaultInterests {
		t.Error("should use the built-in interests")
	}
}

// The headline page follows the chosen stories, and is not offered to the editor.
func TestEditorHeadlinesLast(t *testing.T) {
	asked := fakeClaude(t, `{"picks":[{"number":3,"reason":""},{"number":2,"reason":""},{"number":1,"reason":""}]}`, `{"summaries":[]}`, 200)
	p := testPaper(t)
	b, _ := os.ReadFile(p.cfgPath)
	feed := regexp.MustCompile(`http://[^"]+/feed`).FindString(string(b))
	news := strings.Replace(feed, "/feed", "/feed?news", 1)
	os.WriteFile(p.cfgPath, []byte(strings.Replace(string(b), `"sections":[`, `"sections":[{"name":"News","headlines":1,"feeds":[{"name":"N","url":"`+news+`"}]},`, 1)), 0o644)
	// The headline section reads the same feed first and so claims all its stories
	// unless the second section has a list of its own.
	cfg, _ := loadConfig(p.cfgPath)
	base := strings.TrimSuffix(feed, "/feed")
	for i := range 3 {
		cfg.Sections[1].Links = append(cfg.Sections[1].Links, Link{Title: fmt.Sprintf("Link %d", i), URL: fmt.Sprintf("%s/x%d", base, i)})
	}
	_, arts, err := build(t.Context(), cfg, p.out, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(arts); got != "Link 2|Link 1|Link 0|News headlines" {
		t.Errorf("got %s", got)
	}
	if strings.Contains((*asked)[0], "Story 0") {
		t.Error("headlines were offered to the editor")
	}
}
