package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"log"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"golang.org/x/net/html"
)

const (
	picWidth, picHeight = 1264, 1680 // Paperwhite 12 screen
	minPicSide          = 80         // smaller ones are icons
	maxPixels           = 40_000_000 // refuse files that would unpack to something huge
	maxPicsPerArticle   = 30
	maxPicBytes         = 15 << 20 // whole issue; Gmail refuses mail over 25 MB, and encoding adds a third
)

// Pic is a picture ready for the book.
type Pic struct{ JPEG []byte }

const picEnd = `"/></p>` + "\n"

// picBlock is the placeholder render writes; addPictures and placePictures
// later remove it or give it a real file name.
func picBlock(n int, alt string) string {
	return fmt.Sprintf(`<p class="pic"><img src="pic:%d" alt="%s`, n, esc(alt)) + picEnd
}

var picRE = regexp.MustCompile(`<p class="pic"><img src="pic:(\d+)" alt="[^"]*"/></p>\n(<p class="caption">[^<]*</p>\n)?`)

func (c *cleaner) picture(n *html.Node) string {
	for _, k := range []string{"width", "height"} {
		if v, err := strconv.Atoi(strings.TrimSuffix(attr(n, k), "px")); err == nil && v < minPicSide {
			return ""
		}
	}
	src := c.link(picSrc(n))
	if src == "" || c.seen[src] {
		return ""
	}
	c.seen[src] = true
	c.srcs = append(c.srcs, src)
	return picBlock(len(c.srcs)-1, shorten(cleanText(attr(n, "alt")), 200))
}

// picSrc finds the picture's address, including where lazy loaders hide it.
func picSrc(n *html.Node) string {
	for _, k := range []string{"src", "data-src", "data-lazy-src", "data-original"} {
		if v := strings.TrimSpace(attr(n, k)); v != "" && !strings.HasPrefix(v, "data:") {
			return v
		}
	}
	if f := strings.Fields(attr(n, "srcset")); len(f) > 0 && !strings.HasPrefix(f[0], "data:") {
		return strings.TrimSuffix(f[0], ",")
	}
	return ""
}

var errSmall = errors.New("too small")

// addPictures downloads the article's pictures. One that can't be used is
// removed with its caption and counted, never fatal.
func (f *Fetcher) addPictures(ctx context.Context, a *Article) {
	var want []int
	for _, m := range picRE.FindAllStringSubmatch(a.Body, -1) {
		if n, _ := strconv.Atoi(m[1]); n < len(a.srcs) {
			want = append(want, n)
		}
	}
	a.LeftOut = 0
	if len(want) > maxPicsPerArticle {
		a.LeftOut = len(want) - maxPicsPerArticle
		want = want[:maxPicsPerArticle]
	}
	got := make([][]byte, len(a.srcs))
	errs := make([]error, len(a.srcs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, n := range want {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			src := a.srcs[n]
			if b, ok := a.embedded[src]; ok {
				got[n], errs[n] = grayJPEG(b)
				return
			}
			if !a.Archived.IsZero() { // the original file may be gone or changed too
				src = "https://web.archive.org/web/" + a.Archived.Format("20060102150405") + "im_/" + src
			}
			const types = "image/jpeg, image/png, image/gif, image/webp;q=0.8"
			b, _, _, err := f.get(ctx, src, types)
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() { // big pictures time out now and then
				b, _, _, err = f.get(ctx, src, types)
			}
			if err == nil {
				got[n], err = grayJPEG(b)
			}
			errs[n] = err
		})
	}
	wg.Wait()
	number := map[int]int{}
	failed := map[string]int{}
	for _, n := range want {
		if err := errs[n]; err != nil {
			if !errors.Is(err, errSmall) {
				a.LeftOut++
				var ue *url.Error
				if errors.As(err, &ue) {
					err = ue.Err
				}
				u, _ := url.Parse(a.srcs[n])
				failed[u.Hostname()+": "+err.Error()]++
			}
			continue
		}
		if len(got[n]) > f.picBudget {
			a.LeftOut++
			failed["issue is at its size limit"]++
			continue
		}
		f.picBudget -= len(got[n])
		number[n] = len(a.Pics)
		a.Pics = append(a.Pics, Pic{got[n]})
	}
	for why, n := range failed {
		log.Printf("pictures: %s: %d left out: %s", a.Title, n, why)
	}
	a.Body = picRE.ReplaceAllStringFunc(a.Body, func(s string) string {
		m := picRE.FindStringSubmatch(s)
		n, _ := strconv.Atoi(m[1])
		if j, ok := number[n]; ok {
			return strings.Replace(s, `src="pic:`+m[1]+`"`, fmt.Sprintf(`src="pic:%d"`, j), 1)
		}
		return ""
	})
}

func picFile(article, n int) string { return fmt.Sprintf("pic-%02d-%02d.jpg", article+1, n+1) }

// placePictures gives the placeholders their file names in the book.
func placePictures(a Article, article int) Article {
	a.Body = picRE.ReplaceAllStringFunc(a.Body, func(s string) string {
		m := picRE.FindStringSubmatch(s)
		n, _ := strconv.Atoi(m[1])
		return strings.Replace(s, `src="pic:`+m[1]+`"`, `src="`+picFile(article, n)+`"`, 1)
	})
	return a
}

// grayJPEG shrinks a picture to the Kindle's screen and makes it grayscale.
func grayJPEG(b []byte) ([]byte, error) {
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("unreadable picture: %w", err)
	}
	w, h := cfg.Width, cfg.Height
	if w < minPicSide || h < minPicSide {
		return nil, errSmall
	}
	if w > maxPixels/h {
		return nil, fmt.Errorf("picture too large (%s, %dx%d)", kind, w, h)
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("unreadable picture: %w", err)
	}
	scale := min(1, float64(picWidth)/float64(w), float64(picHeight)/float64(h))
	dst := image.NewGray(image.Rect(0, 0, max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5))))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src) // see-through areas print white
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
