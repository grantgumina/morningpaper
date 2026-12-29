package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

func testPNG(w, h int, c color.Color) []byte {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		m.Set(i%w, i/w, c)
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}

func TestGrayJPEG(t *testing.T) {
	b, err := grayJPEG(testPNG(2528, 1000, color.NRGBA{255, 0, 0, 0})) // fully see-through
	if err != nil {
		t.Fatal(err)
	}
	m, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	g, ok := m.(*image.Gray)
	if !ok || m.Bounds().Dx() != 1264 || m.Bounds().Dy() != 500 {
		t.Fatalf("%T %v", m, m.Bounds())
	}
	if g.GrayAt(600, 250).Y < 250 {
		t.Error("see-through picture should print white")
	}
	if _, err := grayJPEG(testPNG(40, 40, color.Black)); err != errSmall {
		t.Errorf("icon: %v", err)
	}
	if _, err := grayJPEG([]byte("<svg/>")); err == nil {
		t.Error("not a picture, but accepted")
	}
}

func TestPictures(t *testing.T) {
	big := testPNG(300, 200, color.Gray{90})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.png", "/lazy.png":
			w.Write(big)
		case "/icon.png":
			w.Write(testPNG(20, 20, color.Black))
		case "/story":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body><article><p>`+strings.Repeat("Words in a test story, enough to count. ", 40)+`</p>
<figure><a href="/x"><picture><source srcset="a.avif"><img src="/a.png" alt="A &quot;chart&quot; &lt;b&gt;"></picture></a><figcaption>What it <b>shows</b></figcaption></figure>
<p>Before <img src="/icon.png"> after <img src="/a.png"></p><p><img src="data:image/gif;base64,R0lGOD" data-src="/lazy.png"></p>
<figure><img src="/missing.png"><figcaption>Orphan caption</figcaption></figure>
<p>`+strings.Repeat("More words in a test story to finish it. ", 40)+`</p></article></body></html>`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	s := Story{Section: "S", Title: "t", URL: srv.URL + "/story"}
	f := NewFetcher(true)
	f.pictures = true
	a, err := f.Article(context.Background(), s, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Pics) != 2 || a.LeftOut != 1 {
		t.Errorf("%d pictures, %d left out, want 2 and 1\n%s", len(a.Pics), a.LeftOut, a.Body)
	}
	if !strings.Contains(a.Body, `<p class="caption">What it shows</p>`) || strings.Contains(a.Body, "Orphan") {
		t.Errorf("captions: %s", a.Body)
	}
	book, err := buildEPUB("T", time.Now(), []Article{a})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pic-01-01.jpg", "pic-01-02.jpg"} {
		if !bytes.Contains(book, []byte("OEBPS/"+want)) || !strings.Contains(placePictures(a, 0).Body, want) {
			t.Errorf("%s missing", want)
		}
	}
	f.pictures = false
	if a, err = f.Article(context.Background(), s, 100); err != nil || len(a.Pics) != 0 || strings.Contains(a.Body, "<img") || strings.Contains(a.Body, "Orphan") || a.LeftOut < 3 {
		t.Errorf("switched off: %v, %d pictures, %d left out\n%s", err, len(a.Pics), a.LeftOut, a.Body)
	}
	f.pictures, f.picBudget = true, 10
	if a, err = f.Article(context.Background(), s, 100); err != nil || len(a.Pics) != 0 || a.LeftOut != 3 {
		t.Errorf("no room: %v, %d pictures, %d left out", err, len(a.Pics), a.LeftOut)
	}
}

func FuzzPictures(f *testing.F) {
	f.Add(`<p>a<figure><a><img src=x alt="&lt;&quot;"></a><figcaption>c<p>d</figcaption></figure><ul><img src=y><li><picture><img src=z>`)
	f.Fuzz(func(t *testing.T, s string) {
		doc, err := html.Parse(strings.NewReader(s))
		if err != nil {
			t.Skip()
		}
		base, _ := url.Parse("https://example.com/a")
		out, _, srcs := render(doc, base, "t", true)
		if err := wellFormed("<x>" + out + "</x>"); err != nil {
			t.Fatalf("not well-formed: %v\n%s", err, out)
		}
		if n := len(picRE.FindAllString(out, -1)); n != len(srcs) || n != strings.Count(out, "<img") {
			t.Fatalf("%d placeholders, %d addresses\n%s", n, len(srcs), out)
		}
	})
}
