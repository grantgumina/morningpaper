# morningpaper

Builds an EPUB newspaper for Kindle from the feeds in `feeds.json`. No keys needed.

    go run . -config feeds.json -out issues

The issue is written to `issues/YYYY-MM-DD.epub`. The log says why each story was kept or skipped.
Add `-allow-private` only when the machine reaches the web through a local proxy (as Claude's cloud machines do). Without it, the program refuses links to private and Tailscale addresses.

## How it picks stories

Feeds marked `"favorite": true` go first: each gets its newest new stories, up to `favorites_per_day` (2). Stories over that limit wait for a later issue. The other feeds fill what is left. There is no other ranking. It takes one story from each section in turn, in feed order, until it has `articles`. Pages that aren't HTML, or have fewer than `min_words`, are replaced by the next story in that section. If a page fails but the feed carried the full text, the feed text is used. Fewer than 3 usable articles fails the run. Pictures are printed in grayscale, sized for a Paperwhite (1264x1680). Set `"pictures": false` in `feeds.json` to leave them out. An issue holds up to 15 MB of pictures and 30 per article, so it still fits in an email. If any are left out, the line under the headline says how many.
Reader comments, author bios and sign-up boxes are removed first (`prune.go`). Stories whose page says it is subscriber-only are kept if the free part is long enough, and marked "free preview only".
Stories that were already sent to the Kindle are not used again.

## Feeds that carry whole stories

`"feed_only": true` on a feed prints the text in the feed and never opens the story's page or its pictures. Blocks and Files uses it: its feed has the full stories, but its pages turn bots away.

## Newsletters that arrive by email

A feed with `mail` instead of `url` is read from the Gmail account in `SMTP_USER`, with the same app password:

    { "name": "Money Stuff", "mail": { "from": "noreply@news.bloomberg.com", "subject": "Money Stuff:", "skip": "Money Stuff: The Podcast" } }

`from` is the exact sender, `subject` is how the subject has to start, and `skip` leaves out subjects that start with it. You have to be subscribed to the newsletter with that account. An app password can open the whole mailbox, but only messages that match are downloaded, and the mailbox is opened read-only, so nothing is marked read, moved or deleted. It looks in all mail and in the trash. A message counts only if Gmail confirmed its sender (DMARC). Pictures and the footer are left out. If the mailbox can't be read, the paper goes out without the newsletter. `IMAP_HOST` changes the server from `imap.gmail.com:993`.

## Skipping paid stories

`"free_only": true` on a feed skips stories whose page says they are for subscribers only, and the next one takes the slot. If the page can't be read, the story is skipped too, because the feed alone doesn't say which are paid. Noahpinion uses it.

## Choosing which posts a feed gives

- `"only_categories": ["Articles"]` keeps only posts the feed files under one of those categories. Stratechery uses it: "Articles" are its free essays. Paid updates, interviews, videos and weekly roundups are filed elsewhere.
- `"skip_audio": true` leaves out podcast episodes, which carry a sound file in the feed.
- `"skip_titles": ["VFYW"]` leaves out posts with one of those texts in the title.
- `"lead_only": true` prints a newsletter's opening piece, up to its first divider line, from the feed. The Weekly Dish uses it: its Friday column is in the free part, followed by podcast notes, the window contest and paid sections. A post with no divider is printed only if it is free to read.

## Paper summaries and other finished articles

Any `.html` file in a `papers` folder inside the issues folder (`-out`) goes into the next issue, in a "Papers" section at the front. These are extra and don't count toward `articles`. Each file is used once, by file name: `sent.json` remembers it, so files can stay where they are. To print a corrected version, save it under a new name. A file that can't be used is logged and skipped.

    <title>Headline</title>
    <meta name="source" content="SOSP 2023">                   <!-- needed; shown as "From SOSP 2023" -->
    <meta name="url" content="https://arxiv.org/abs/2309.06180">
    <meta name="author" content="Summary by Claude of a paper by ...">
    <meta name="date" content="2023-09-12">
    <meta name="description" content="Teaser for the front page.">
    <p>Text, headings, lists and tables.</p>
    <figure><img alt="..." src="data:image/png;base64,..."><figcaption>...</figcaption></figure>

Pictures have to be inside the file as `data:` addresses. Nothing is downloaded for these articles.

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
