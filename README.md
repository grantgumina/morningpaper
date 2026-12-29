# morningpaper

Builds an EPUB newspaper for Kindle from the feeds in `feeds.json`. No keys needed.

    go run . -config feeds.json -out issues

The issue is written to `issues/YYYY-MM-DD.epub`. The log says why each story was kept or skipped.
Add `-allow-private` only when the machine reaches the web through a local proxy (as Claude's cloud machines do). Without it, the program refuses links to private and Tailscale addresses.

## How it picks stories

There is no ranking yet (build step 2). It takes one story from each section in turn, in feed order, until it has `articles`. Pages that aren't HTML, or have fewer than `min_words`, are replaced by the next story in that section. If a page fails but the feed carried the full text, the feed text is used. Fewer than 3 usable articles fails the run. Pictures are printed in grayscale, sized for a Paperwhite (1264x1680). Set `"pictures": false` in `feeds.json` to leave them out. An issue holds up to 15 MB of pictures and 30 per article, so it still fits in an email. If any are left out, the line under the headline says how many.
Reader comments, author bios and sign-up boxes are removed first (`prune.go`). Stories whose page says it is subscriber-only are kept if the free part is long enough, and marked "free preview only".
Stories that were already sent to the Kindle are not used again.

## Headline sections

A section with `"headlines": 15` prints up to 15 headlines from the last two days, with the summaries from its feeds, on one page. Nothing is downloaded from the articles themselves, so it suits subscription sites such as WSJ and NYT. These pages don't count towards `articles`.

## Full-text headline archiving

If a section has `"headlines": 15` and `"archive_headlines": true`, the program will attempt to submit each headline URL to `archive.today` (also known as `archive.is` or `archive.ph`). If successful, it fetches the full archived copy of the article, bypassing paywalls, and includes it as a full article in the issue. 

*Note:* `archive.today` employs anti-bot measures (like Cloudflare/CAPTCHA). This feature uses a standard HTTP submission which may occasionally be blocked. If it fails, the headline is skipped, and the program continues with the next one. For heavy usage, consider pre-archiving URLs or using a headless browser integration.

## Feeds that carry whole stories

`"feed_only": true` on a feed prints the text in the feed and never opens the story's page or its pictures. Blocks and Files uses it: its feed has the full stories, but its pages turn bots away.

## Send it every morning

Every push to `main` is tested, built and published as `ghcr.io/grantgumina/morningpaper` by `.github/workflows/image.yml`.

In Portainer, add a stack with the contents of `compose.yaml`, and set `SMTP_USER` (a Gmail address), `SMTP_PASSWORD` (a Gmail app password) and `KINDLE_EMAIL` as its environment variables. To send an issue right away as a test:

    docker exec morningpaper /morningpaper -send

It then sends one every day at `send_at` (in `timezone`, both in `feeds.json`). It tries three times, then emails `SMTP_USER` to say what went wrong. If the machine was off at the send time, the issue goes out when it starts again. Issues and `sent.json`, the log of what was sent, are kept in the `issues` volume. `docker logs morningpaper` shows the next send time.

`feeds.json` is part of the image. To change it, push the change, wait for the build, then use "Pull and redeploy" in Portainer.

The image is public, so never put a key or an address in this repository's files.

## Archived copies

Copies come from the Wayback Machine, and are dated under the headline.

- A page that was taken down (404 or 410) is read from its archived copy automatically.
- `"prefer_archived": true` in `feeds.json` prints the copy saved closest to publication, so later edits don't show. If there is no copy yet, the live page is used.
- Old stories that no feed carries go in a section's `links`. With no `date`, the oldest copy is used:

      { "name": "From the archive", "links": [
        { "title": "Some old post", "url": "https://example.com/post", "date": "2015-06-30" } ] }

Pages that are subscriber-only, or that refuse the request, are never looked up in the archive.

## Checks

    go test .
    go test -run xxx -fuzz FuzzClean -fuzztime 20s -fuzzminimizetime 1x .
    go test -run xxx -fuzz FuzzPictures -fuzztime 20s -fuzzminimizetime 1x .
    java -jar epubcheck.jar issues/*.epub     # `pip download epubcheck` bundles the jar
