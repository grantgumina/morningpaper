package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// coverPNG draws a grayscale cover with the date and lead headlines, so issues
// are easy to tell apart in the Kindle library.
func coverPNG(title string, now time.Time, arts []Article) ([]byte, error) {
	const w, h, m = 1264, 1680, 90
	img := image.NewGray(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	face := func(ttf []byte, size float64) (font.Face, error) {
		f, err := opentype.Parse(ttf)
		if err != nil {
			return nil, err
		}
		return opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	}
	size := 130.0
	big, err := face(gobold.TTF, size)
	for err == nil && size > 40 && font.MeasureString(big, title).Ceil() > w-2*m {
		size -= 6
		big, err = face(gobold.TTF, size)
	}
	if err != nil {
		return nil, err
	}
	mid, err := face(goregular.TTF, 44)
	if err != nil {
		return nil, err
	}
	head, err := face(gobold.TTF, 54)
	if err != nil {
		return nil, err
	}
	small, err := face(goregular.TTF, 34)
	if err != nil {
		return nil, err
	}
	text := func(f font.Face, x, y int, s string) {
		(&font.Drawer{Dst: img, Src: image.Black, Face: f, Dot: fixed.P(x, y)}).DrawString(s)
	}
	center := func(f font.Face, y int, s string) { text(f, (w-font.MeasureString(f, s).Ceil())/2, y, s) }
	rule := func(y, t int) {
		draw.Draw(img, image.Rect(m, y, w-m, y+t), image.NewUniform(color.Black), image.Point{}, draw.Src)
	}
	rule(110, 8)
	center(big, 260, title)
	rule(320, 3)
	center(mid, 390, now.Format("Monday, January 2, 2006"))
	rule(425, 3)
	y := 540
	for _, a := range leads(arts) {
		lines := wrapText(head, a.Title, w-2*m)
		if len(lines) > 3 {
			lines = append(lines[:2], lines[2]+"…")
		}
		if y+len(lines)*66+80 > h-m {
			break
		}
		text(small, m, y, strings.ToUpper(a.Section))
		y += 64
		for _, l := range lines {
			text(head, m, y, l)
			y += 66
		}
		y += 60
	}
	var b bytes.Buffer
	err = png.Encode(&b, img)
	return b.Bytes(), err
}

// leads orders stories for the cover: the first of each section, then the second.
func leads(arts []Article) []Article {
	var out []Article
	gs := grouped(arts)
	for i := range arts {
		for _, g := range gs {
			if i < len(g.idx) && arts[g.idx[i]].digest == nil {
				out = append(out, arts[g.idx[i]])
			}
		}
	}
	return out
}

func wrapText(f font.Face, s string, width int) []string {
	var lines []string
	cur := ""
	for _, word := range strings.Fields(s) {
		next := strings.TrimSpace(cur + " " + word)
		if cur != "" && font.MeasureString(f, next).Ceil() > width {
			lines = append(lines, cur)
			next = word
		}
		cur = next
	}
	return append(lines, cur)
}
