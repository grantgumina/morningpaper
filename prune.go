package main

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// Page parts that aren't the article: reader comments, author bios, sign-up
// boxes and the like. They must go before the text is extracted, or they end up
// in the paper and count towards the word minimum.
var clutter = set(`comments comments-area comment-list commentlist comment-respond respond disqus_thread
	conversation-policy author-bio author-box about-author newsletter-signup newsletter-inline
	subscription-widget-wrap subscription-widget button-wrapper paywall sharedaddy share-buttons
	related-posts jp-relatedposts post-navigation posted-on`)

// prune removes clutter from the page, matching whole class names and ids only.
func prune(n *html.Node) {
	for k := n.FirstChild; k != nil; {
		next := k.NextSibling
		if k.Type == html.ElementNode && isClutter(k) {
			n.RemoveChild(k)
		} else {
			prune(k)
		}
		k = next
	}
}

func isClutter(n *html.Node) bool {
	switch n.Data {
	case "html", "head", "body", "main", "article":
		return false
	}
	for _, t := range strings.Fields(strings.ToLower(attr(n, "class") + " " + attr(n, "id"))) {
		if clutter[t] {
			return true
		}
	}
	return false
}

var notFree = regexp.MustCompile(`"isAccessibleForFree"\s*:\s*"?(?i:false)`)

// paywalled reports whether the page's own metadata says the text is cut off
// for readers who don't subscribe.
func paywalled(page []byte) bool { return notFree.Match(page) }

var tailHeading = regexp.MustCompile(`(?i)<h[23]>(further reading|related( (articles|posts|stories|reading))?|you (may|might) also like|share this( post)?|leave a (comment|reply))[:.…]*</h[23]>`)

// embedHeading introduces a copy-paste box for a picture; the box itself is dropped.
var embedHeading = regexp.MustCompile(`(?i)<(h[23]|p)>(share|embed) this (image|infographic|graphic|chart) (on|to|in) your (own )?(site|website|blog)[:.]?</(h[23]|p)>\n?`)

// pictures counts the real pictures under n, ignoring tracking pixels.
func pictures(n *html.Node) int {
	c := 0
	if n.Type == html.ElementNode && n.Data == "img" && attr(n, "width") != "1" && attr(n, "height") != "1" {
		c++
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		c += pictures(k)
	}
	return c
}

// trimTail cuts a closing "Further Reading" style block, but only when it is a
// small part of the story.
func trimTail(body string) string {
	at := tailHeading.FindAllStringIndex(body, -1)
	if len(at) == 0 {
		return body
	}
	if i := at[len(at)-1][0]; i > len(body)*3/4 {
		return body[:i]
	}
	return body
}
