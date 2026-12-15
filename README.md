# twtxter

A terminal client for [twtxt](https://twtxt.dev), the decentralised
microblog made of plain text files. It is built with Bubble Tea v2.

![twtxter: the sidebar with views and followed feeds, the timeline of conversations, and a reply thread drawn as a tree in the reading pane](assets/screenshot.png)

## Features

- **All current twtxt.dev extensions:**
  - Twt Hash v1 and v2 (the v2 epoch is 2026‑07‑01).
  - Twt Subject threads.
  - Multiline twts (U+2028).
  - Metadata.
  - The multi-user User-Agent.
  - Archive Feeds, both reading `# prev` chains and rotating your own feed.
  - The deprecated Hash Tag, for rendering only.
- **Inbox layout:** sidebar, a narrow list of compact rows (who, when, a short preview) and a wide reading pane where the full twt and its conversation open, like mail. It collapses to an icon rail below 140 columns and to one pane below 100. `ctrl+b` hides or shows the sidebar, and twtxter remembers your choice the next time it starts.
- **Threads as a hybrid tree:** replies follow the twtxt convention. A reply in conversation (`r`) carries the subject of the twt it answers plus an @-mention of its author, so it sits next to that twt, in time order, whichever client wrote it: at the top level, or inside a branch. The composer keeps the subject out of sight but starts with the `@nick` of whom you're answering, so you can write on from it (`@nick, that looks great!`) or delete it. `r` on a reply (not the twt that starts the conversation) starts yours with a `> ` quote of its first two lines, introduced by `@nick, re:`, so everyone can tell which twt you're answering; images and code blocks in it are quoted as `[image]` and their first line of code. Previews in the timeline leave quotes out and show the reply's own words. `R` branches off a sub-thread whose subject is that twt itself: the only kind of reply that nests a level deeper, in every client.
  - Replies are drawn with guide rails.
  - Branches deeper than four levels collapse into a row that you zoom into, with breadcrumbs. A twt you pick in the list is always shown and highlighted in its thread: the pane zooms and unfolds as far as it takes.
  - `+`/`-` folds replies.
  - `t` switches to a flat, chronological view.
  - `z` maximizes the pane.
- **Unambiguous names:** nicks aren't unique, so authors show with their domain (`xuu xuu.example`). In mentions and other inline places the domain appears only when two known feeds share a nick (`@xuu@pod.example`), and the composer never guesses which of them a typed `@xuu` means.
- **Markdown rendering** (the yarn subset): **bold**, _italic_, `code`, fenced code blocks, quotes, lists, links and images.
  - Links get numbered references, opened with `o`, and are clickable OSC 8 hyperlinks.
- **Images that work everywhere:**
  - kitty and Ghostty: Kitty graphics with Unicode placeholders.
  - Other terminals: half-block rendering.
  - The image viewer (`i`) uses iTerm2 or Sixel where the terminal supports them.
  - Feeds without an avatar get a generated pixel-art one (a silhouette in the author's colors), drawn the same way as real avatars so they all look alike.
- **Unread tracking:** read state persists, and a "N new since you left" divider marks where you stopped. `␣` jumps to the next unread twt. A feed's history isn't news: when twtxter first fetches a feed (one you follow, or one it peeks at), only its replies to you and mentions of you from the last 7 days start unread.
- **Mentions** from any feed, including feeds you don't follow. Alerts appear as toasts and terminal notifications (OSC 9, 777 or 99, or a bell).
- **Discovery:**
  - Feeds your follows follow are suggested, ranked by how many of your follows share them.
  - Feeds that mention you or talk in your threads are fetched as anonymous "peeks".
  - Missing conversation starts are looked up automatically.
  - [On a shared server](#on-a-shared-server), everyone's feed there is suggested too, and a Local view shows what they all write.
- **Feeds on the web, Gemini and Gopher:** follow `https://`, `gemini://` and `gopher://` feeds alike; avatars and images load from all three.
  - Gemini certificates are trusted on first use (see [Gemini certificates](#gemini-certificates)).
  - Neither protocol has conditional requests, so twtxter compares each download with the last one and skips the work when nothing changed.
- **Your feed stays a plain file:** you post, reply, edit and delete, follow and unfollow (as `# follow` lines in your own feed), and edit metadata. A publish hook you choose uploads it after each change. Each save also stamps `# client = twtxter/<version>`, so the field always names the version that last wrote your feed.
- **Or your account on a pod:** connect to a [twtxter-web](https://git.mills.io/fastidious/twtxter-web) pod such as twtxter.com, and twtxter shows that account instead: what you read, bookmark, mute, follow and post here is the same on the web. See [On a pod](#on-a-pod).
- **Search** (FTS5), bookmarks, mutes, keyword and regex filters, and a grouped-by-conversation timeline (`g`).
- **Configurable:** TOML config, every key remappable, five built-in themes plus custom ones, and light and dark detection.

## Install

Download the archive for your system from the
[releases](https://git.mills.io/fastidious/twtxter/releases) (macOS, Linux
and FreeBSD, amd64 and arm64), check it against the checksums file, and put
`twtxter` on your PATH. The macOS binaries are signed and notarised.

Or install it with Go 1.27.4 or later:

```sh
go install git.mills.io/fastidious/twtxter/cmd/twtxter@latest
```

Or build it from a clone:

```sh
make install    # or: make build, which puts the binary in bin/twtxter
twtxter
```

The first run asks for your feed's public URL and where to keep your local
`twtxt.txt`, then looks for your feed. An existing local file is used as is.
Otherwise, if you already publish a feed at that URL (over https, http, Gemini
or Gopher), twtxter imports it so your twts and follows carry over, along with
its archives (its `# prev` chain), and takes your nick from it. Then it asks for
your nick and an optional publish command.

Coming from the original [twtxt](https://twtxt.readthedocs.io) client? The first
run reads its configuration (`~/.config/twtxt/config`, or
`~/Library/Application Support/twtxt/config` on macOS). Your URL, nick and
`post_tweet_hook` fill in the forms, with `"$TWTXTER_FEED_FILE"` standing in for
`{twtfile}`, and it offers to follow the feeds in its `[following]` section.
twtxter keeps follows in your feed as `# follow` lines, so they become public
once you publish. Your feed gets a folder of its own (`~/twtxt/twtxt.txt`),
leaving `~/twtxt.txt` to twtxt. If your published feed can't be fetched,
twtxter offers to start from a copy of `~/twtxt.txt` instead.

Later, the palette's "Import follows…" reads the feeds listed in a file or at a
URL: the twtxt client's configuration, another feed's `# follow` lines, or one
`nick url` per line (txtnish's `following` file, or twet's `following:` map).
It shows the ones you don't follow yet and follows them in one publish.

A new, empty feed is offered straight away only when the server says nothing is
published at the URL. When the URL can't be read (offline, a timeout, an error
page), twtxter tries again on `enter` and starts a new feed only on `ctrl+n`,
since publishing it would replace a feed that's there.

If your feed file goes missing later (say, you copied your config to another
machine), twtxter fetches it back from your public URL, archives included,
before it starts.

Flags: `--config path`, `--debug` (writes `debug.log` to the data directory), `--version`.

Files (XDG locations, also on macOS):

| What | Where |
|---|---|
| Config | `~/.config/twtxter/config.toml` |
| Custom themes | `~/.config/twtxter/themes/*.toml` |
| Database (cache, read state, bookmarks) | `~/.local/share/twtxter/twtxter.db` |
| A pod account: its copy, and the token that lets twtxter in | `~/.local/share/twtxter/pods/<pod>-<nick>/` |
| Image cache | `~/.cache/twtxter/media` |

## On a pod

A pod is a website that runs twtxter-web and keeps your feed for you. With an account on one, twtxter can show that account instead of a feed file on your computer. Choose "On a pod" when you first run twtxter, or "Connect to a pod…" in the palette later:

1. Type the pod's address, such as `twtxter.com`.
2. twtxter shows a link and a code. Open the link in a browser, on any device, and sign in as usual.
3. Check that the code is the same, and approve. twtxter never sees your password.

twtxter then copies the account and stays up to date while it's open:

- **The same account in both places:** the timeline, unread twts, bookmarks, mutes, filters and follows are the pod's. The filters in your `config.toml` apply as well; the theme and the layout are this computer's own.
- **Pod view (`8`):** what everyone with an account on the pod writes, whether or not you follow them. It always opens as a plain list, whatever `ui.timeline` says. `g` groups it by conversation until you open it again, and leaves the Timeline as it is.
- **Posting:** twts, replies, edits and deletions go to the pod, which publishes them. If you set a publishing delay on the pod, the status bar counts down and `P` publishes at once.
- **Offline:** everything copied stays readable and searchable. What you mark as read, bookmark or mute is sent when the pod is back. Posting, editing and following need the pod: if it can't be reached, your text comes back to send again or to keep as a draft.
- **Your profile (`M`):** the description and links. Your avatar and the rest of the account are in the pod's settings, in a browser.

Your local feed isn't touched meanwhile: twtxter leaves `[me]`, `[publish]` and the feed file as they are, and runs no hook. "Disconnect from…" in the palette brings it back. You can also disconnect twtxter from the pod, under Connected apps in its settings. That's the one to use for a computer you no longer have.

twtxter keeps one account open at a time. The pod needs twtxter-web v0.1.52 or later.

## On a shared server

On a server where many people have accounts (a tilde, a pubnix) the administrator can set twtxter up for everyone at once in `/etc/twtxter.conf` (or `/usr/local/etc/twtxter.conf`). Each user then just runs `twtxter`: there's no setup to go through and no publish command, because the web server publishes each feed file as it is.

```toml
# /etc/twtxter.conf
[me]
nick = "%user"                            # the default
feed_file = "%home/public_html/twtxt.txt"
url = "https://example.com/~%user/%twtxt"
```

In `[me]`, `%user` is the account's login name, `%home` its home folder and `%twtxt` the feed file's name (here `twtxt.txt`). Anything else after a `%` is left as it is. Paths and URLs can't use the nick: renaming yourself would move your feed, and change your twt hashes.

The file takes every other setting of `config.toml` too, as the server's defaults. Each user's own `~/.config/twtxter/config.toml` comes after it and overrides it setting by setting. twtxter doesn't write one for them: the first setting they change (a theme, the sync interval) starts it, holding just that. To use a different feed, a user sets their own `[me]`.

The first time a user runs twtxter, it creates their feed file and any missing folder for it. It makes both readable by everyone, whatever their umask, so the web server can serve them. Then it checks the feed is online at its URL. If it isn't, it says why, when it can tell: often the web server isn't allowed into a home folder (`chmod o+x ~` lets it in without listing it).

twtxter ignores a system file that another user can change (one that isn't root's or yours, or that group or others can write to), and says so: a publish command in it would run as every user.

### Everyone on the server

twtxter lists the server's accounts (`getent passwd`, or `/etc/passwd`, from user ID 1000 on). Every account whose feed file, by the system file's `[me]`, exists and isn't empty has a local feed. Then:

- **Local view (`8`):** what everyone on the server writes, you included, whether or not you follow them, newest first. Like a pod's Pod view, it always opens as a plain list; `g` groups it by conversation. The Timeline stays the feeds you follow.
- **Discover (`5`):** the local feeds you don't follow are suggested, marked "on" the server, after the ones your follows follow; the latest to post comes first.

Local feeds are fetched from their public URLs, anonymously, as peeks are, but on `sync.interval` like the feeds you follow, and they don't count against `discovery.max_peek_feeds`. A feed counts as local by the URL it's fetched from: a feed elsewhere can't claim a local URL to get into the Local view. The accounts are listed again every 10 minutes, so new feeds appear and deleted ones go. Set `discovery.local = false` to leave all this out.

## How publishing works

This is for a feed in a file on your computer. [On a pod](#on-a-pod), the pod publishes it.

Your local `twtxt.txt` is the source of truth. Every change does three things:

1. **Writes the file atomically:** to a temp file, then renamed into place. The order of lines and any comments you added by hand are kept.
2. **Runs your `[publish] hook`** with `sh -c`, in the feed's directory.
3. **Shows the result:** while it runs, the status bar shows `publishing…`. A failure shows the command's output, and `⇡ unpublished` stays until a publish succeeds (`P` retries).

**Delaying new twts and replies:** with `[publish] delay = true`, a new twt or reply is saved to your feed right away (you see it, marked `◷ not published yet`) but the hook runs only after `delay_for` (3 minutes by default, 10s to 1h). Until then you can still edit or delete it, before anyone sees it or replies to it. The status bar counts down (`◷ publishing in 2m 41s`), and `P` publishes at once. Anything else you change meanwhile (an edit, a follow, …) waits too, since publishing it would publish the held twt. Each new twt or reply, and each edit of a held one, restarts the wait. Deleting the held twt publishes right away, as there's nothing left to wait for. Twts keep the time you wrote them. Quitting publishes first and quits only once that worked: if it fails, twtxter stays open with the error, and `q` again quits. Hiding with `ctrl+z` leaves the countdown to the twtxter in the background, which publishes on time.

```toml
[publish]
delay = true
delay_for = "3m"
```

**Archiving:** when your feed grows past `archive.max_twts`, a post writes its oldest twts into `twtxt-YYYY-MM-DD.txt` next to it, and every publish lists that file in `$TWTXTER_CHANGED_FILES` until it's online. Only once the archive is at its public URL does twtxter remove those twts from your feed, point `# prev` at it and publish again, so your published feed never links to an archive that isn't there. With a command that uploads just the feed file, archiving waits (and says so once a session); upload the folder or the changed files instead.

**Safety check:** twtxter won't replace your published feed with a much smaller one without asking. Before running the hook, it compares your local feed (twts, follows, and the twts in archives next to it) with what it last published. If publishing would drop more than half of it (and at least 5 entries), it asks "Publish anyway?" instead. With no record of a publish yet (a new install, another machine, a changed URL), it fetches your published feed once to compare against.

The hook gets these environment variables:

| Variable | Value |
|---|---|
| `TWTXTER_FEED_FILE` | absolute path of your feed |
| `TWTXTER_FEED_DIR` | its directory |
| `TWTXTER_CHANGED_FILES` | changed files, newline separated (archives included) |
| `TWTXTER_ACTION` | `post`, `edit`, `delete`, `follow`, `unfollow`, `metadata`, `archive`, or `test` (a test run from Publishing settings) |
| `TWTXTER_TWT_HASH` | hash of the affected twt, if any |

Recipes:

```toml
[publish]
# upload just the feed file (archiving then waits: see Archiving above)
hook = 'rsync -az "$TWTXTER_FEED_FILE" me@example.com:/var/www/twtxt.txt'

# when the feed has a folder of its own: sync the folder (archives included)
hook = 'rsync -az "$TWTXTER_FEED_DIR/" me@example.com:/var/www/twtxt/'

# scp just what changed
hook = 'echo "$TWTXTER_CHANGED_FILES" | xargs -I{} scp {} me@example.com:/var/www/twtxt/'

# a git repository served by GitHub/Codeberg Pages
hook = 'cd "$TWTXTER_FEED_DIR" && git add -A && git commit -qm "twtxt: $TWTXTER_ACTION" && git push -q'
```

Without a hook, changes are saved locally only (you'll be reminded once).

Hooks are guarded against accidents:

- **Feed directly in your home folder (or `/`):** twtxter refuses commands
  that use `$TWTXTER_FEED_DIR`, and runs the rest in an empty folder, so a
  command can't publish everything around your feed.
- **Timeouts:** a timed-out hook is stopped together with everything it
  started.
- **No terminal:** hooks run detached from it, so `ssh` or `git` fail with an
  error instead of waiting on a password prompt you can't see. Use keys
  (and `ssh-agent`) for hosts you publish to.

To change the hook from inside twtxter, open the palette (`ctrl+p`) and choose
**Publishing settings…**. You can edit the command and timeout, turn the
delay for new twts and replies on or off and set it, press
`ctrl+t` to test the command as typed (it really runs, with
`TWTXTER_ACTION=test`, and shows its output), and save with `ctrl+s`. Saving
updates `config.toml` in place, keeping your comments, and takes effect
immediately.

## Keys

The defaults use arrows and mnemonics. `?` shows them all in the app, and
`ctrl+p` (or `:`) opens a command palette: everything you can do right now,
grouped by task (write, the selected twt, views, reading, feeds, your feed,
appearance), filtered as you type.

| Move | | Twt | | View & app | |
|---|---|---|---|---|---|
| `↑` `↓` `PgUp` `PgDn` `Home` `End` | move | `n` | new twt | `1`…`7` | timeline, mentions, threads, bookmarks, discover, feeds, your feed |
| `⇥` `→` / `⇧⇥` `←` | next / previous pane | `r` | reply | `g` | group timeline by conversation |
| `⏎` | open / zoom into branch | `R` | branch off a new sub-thread | `t` | thread tree / flat |
| `esc` `⌫` | back / zoom out | `e` `d` | edit / delete yours | `z` | maximize pane |
| `␣` | next unread | `o` `i` `y` | open link, view image, copy | `/` | search |
| | | `b` `m` `f` `p` | bookmark, mute, follow, profile | `ctrl+r` | refresh |
| | | `N` | rename a feed you follow | `8` | everyone on the pod ([on a pod](#on-a-pod)) or [on the server](#everyone-on-the-server) |
| | | `u` `x` | toggle read, raw text | `F` `M` `P` | follow URL, edit metadata, retry publish |
| | | | | `A` `T` `B` `L` | mark this view as read, next theme, hide bots, load archive |
| | | | | `ctrl+z` | hide, keep syncing in the background |

In the composer, `⏎` inserts a line break (stored as U+2028), `ctrl+s` sends,
`ctrl+e` opens `$VISUAL` (or `$EDITOR`, or `vi`), `@` autocompletes the feeds you follow, `:` and
the start of a shortcode or of a word in an emoji's name suggest emoji (`:gri` offers 😀 😁 😬 and
the other grinning faces, `:loud` finds 😭 `:sob:`, the loudly crying face; `tab` or `⏎` picks one,
and a whole shortcode like `:tada:` turns into 🎉 as you type its closing colon), and `esc` keeps a
new twt as a draft.

Rebind anything in the config: the action names are those listed in
[`internal/ui/keys.go`](internal/ui/keys.go).

```toml
[keys]
reply = ["r", "ctrl+r"]   # keys claimed here are removed from other actions
refresh = ["f5"]
```

## In the background

`ctrl+z` hides twtxter without stopping it: the interface closes and your
shell has the terminal back, while a twtxter in the background keeps syncing
your feeds and prints a line for each new twt and mention as it arrives
(mentions also raise the usual notification). A burst shows five lines and
how many more there were.

```
[twtxter] 14:03 lyse: Shipped the new tt2 release with…
[twtxter] 14:05 prologic mentioned you: @me nice avatars…
```

Run `twtxter` to open it again: that stops the one in the background, and a
toast says what arrived meanwhile. It also stops when the terminal closes.
Hiding needs a shell to go back to, so it isn't offered when twtxter is a
terminal window's or tmux pane's only command.

## Configuration

`twtxter` writes a commented `config.toml` on first run, except [on a shared server](#on-a-shared-server) set up for it. All settings:

| Setting | Default | Meaning |
|---|---|---|
| `me.nick`, `me.url`, `me.feed_file` | — | your identity, the public URL (used for twt hashes) and the local file |
| `pod.url`, `pod.nick` | — | the [pod](#on-a-pod) account in use. Connecting writes them and disconnecting removes them; while they're there, `me` and `publish` wait |
| `publish.hook`, `publish.timeout` | `""`, `"60s"` | see above |
| `sync.interval` | `"10m"` | minimum time between fetches of a feed (at least `1m`). The palette's "Sync settings…" changes it, along with `sync.respect_refresh` and `discovery.peek_interval`, without a restart |
| `sync.respect_refresh` | `true` | honor a feed's `# refresh` when it is longer (up to a day) |
| `sync.concurrency`, `sync.timeout` | `8`, `"20s"` | parallel fetches and per-request timeout |
| `ui.theme` | `"twtxter"` | `twtxter`, `catppuccin`, `tokyonight`, `gruvbox`, `ansi` or a custom theme name. Picking a theme (`T` or the palette) saves it here |
| `ui.mode` | `"auto"` | `auto` follows the terminal background; `dark`, `light` |
| `ui.timeline` | `"chronological"` | or `grouped`. `g` switches for the session only; the palette's "Always open the timeline …" saves the current one here |
| `ui.thread_view` | `"tree"` | or `flat`. `t` switches for the session only; the palette's "Always show threads …" saves the current one here |
| `ui.mark_read` | `"on-select"` | a twt is read once selected, in the list or the thread (for a conversation, the twt it opens at); or `explicit` (only `u` and `A` change read state) |
| `ui.soft_limit` | `0` | composer length hint, e.g. `280`; `0` shows a plain count |
| `ui.mouse`, `ui.relative_time` | `true`, `true` | |
| `ui.hide_bots` | `false` | hide twts from bot and RSS-bridge feeds. `B` (or the palette) switches it and saves it here |
| `ui.sidebar_width`, `ui.thread_ratio` | `26`, `60` | layout: the reading pane's share of the width in percent; the list gets the rest |
| `ui.preview_lines` | `2` | lines of text previewed per list row (1–3) |
| `ui.show_domain` | `"always"` | show the feed's domain next to nicks (nicks aren't unique): `always`, `ambiguous` (only when two known feeds share a nick) or `never` |
| `images.protocol` | `"auto"` | `kitty`, `iterm2`, `sixel`, `halfblock`, `identicon` (generated avatars only, nothing fetched) or `none` |
| `images.avatars`, `images.inline_media` | `true`, `true` | |
| `notify.toast`, `notify.terminal` | `true`, `"auto"` | terminal: `osc9`, `osc777`, `osc99`, `bell`, `off` |
| `discovery.peek` | `true` | anonymously fetch feeds that mention you or that your follows talk to |
| `discovery.peek_interval`, `discovery.max_peek_feeds` | `"1h"`, `200` | the interval is at least `10m` |
| `discovery.local` | `true` | [on a shared server](#everyone-on-the-server), suggest everyone's feed there and show the Local view |
| `archive.enabled`, `archive.max_twts`, `archive.keep` | `true`, `1000`, `100` | move your oldest twts into `twtxt-YYYY-MM-DD.txt` archives, once they're published (see Archiving) |

Filters hide or dim twts:

```toml
[[filters]]
kind = "keyword"     # keyword | regex | feed
value = "crypto"
action = "hide"      # hide | dim
```

Unknown keys and invalid values are reported in the app and fall back to
their defaults. A broken file is reported with its line and column.

### Custom themes

Create `~/.config/twtxter/themes/mine.toml` and set `ui.theme = "mine"`. Any
color you don't set comes from `base`.

```toml
base = "twtxter"

[dark]
accent = "#7FD1B9"
border_focus = "#7FD1B9"
unread = "#7FD1B9"
author_lightness = 0.82   # authors get a hue from their URL at this OKLCH lightness…
author_chroma = 0.09      # …and chroma; or give a fixed list: authors = ["#…", "#…"]

[light]
accent = "#1F7A63"
```

The available colors are `text`, `muted`, `faint`, `accent`, `accent_soft`,
`border`, `border_focus`, `surface_sel` (`"none"` for no selection
background), `unread`, `mention`, `warn`, `error`, `success`, `link`, `code`,
`code_bg` and `on_accent`.

## Privacy

- **Feeds you follow** are fetched with
  `twtxter/VERSION (+your-url; @your-nick)`. This is the twtxt convention, so
  feed owners can see their followers.
- **Peek fetches** (discovery, mentions, missing thread parents) send only
  `twtxter/VERSION`, so you don't appear as a follower of feeds you don't
  follow.
- **Gemini and Gopher** requests carry nothing but the URL, so the owners of
  feeds you follow there can't see you as a follower.
- **On a pod**, the pod fetches the feeds, and twtxter talks to the pod (over
  `https` only) and to the sites that host images. The token that lets it in
  is in a file only you can read, never in `config.toml`. It can't be used to
  change your password or passkeys, or to administer the pod.

### Gemini certificates

Most Gemini servers use self-signed certificates. twtxter trusts them the way
SSH trusts host keys: the first time it connects to a capsule, it remembers
the certificate's public key, and from then on it refuses a different one.

- A capsule whose certificate changes shows **⚠ certificate changed** in
  Feeds. Press `⏎` on it to compare the trusted and new fingerprints and
  decide whether to trust the new one. Until you do, its feeds aren't read.
- A new certificate is accepted without asking when the trusted one has
  expired, or when a certificate authority your system trusts signed it for
  that host name.

The fingerprint is the SHA-256 of the certificate's public key. To check one
yourself:

```sh
openssl s_client -connect example.org:1965 -servername example.org </dev/null 2>/dev/null |
  openssl x509 -pubkey -noout | openssl pkey -pubin -outform der | openssl dgst -sha256
```

## Development

```sh
make            # build bin/twtxter
make demo       # run it against realistic fixture feeds (throwaway data in .demo/)
make check      # gofmt check, go vet and the tests
make race       # tests with the race detector
make fuzz       # fuzz the twt and feed parsers (FUZZTIME=30s)
make perf       # 500 feeds / 50k twts performance check
make help       # every target
```

`make demo` starts `tools/fixtureserver`, which serves the fixture feeds. It
then runs twtxter with separate config, data and cache directories, so your
real data is never touched. The server stops when you quit.

The code is organised by layer:

| Package | Role |
|---|---|
| `twtxt` | the spec: parsing, hashing, metadata, the text tokenizer, the line-preserving feed writer, archive rotation and User-Agents (no I/O) |
| `internal/store` | SQLite (pure Go) with FTS5 |
| `fetch` | fetching over HTTP(S) (conditional), Gemini (with certificate pinning) and Gopher; `fetch/fetchtest` runs Gemini and Gopher servers for tests |
| `internal/core` | sync, the in-memory index, threads, discovery and publishing, for a local feed or an account on a pod |
| `internal/pod` | the client for a twtxter-web pod; `internal/pod/podtest` is a pod in memory for tests |
| `imagecache` | fetching images into a disk cache that revalidates daily, and decoding them within a 40-megapixel limit |
| `avatar` | the pixel-art avatar of a feed without one, and the seed of every author color |
| `internal/media` | terminal probing and image rendering |
| `emoji` | emoji shortcodes, from GitHub's [gemoji](https://github.com/github/gemoji) (`go generate ./emoji` refreshes them) |
| `internal/ui` | Bubble Tea models |

### Releasing

```sh
make snapshot          # every release archive into dist/, nothing published
make snapshot-signed   # the same, with the macOS binaries signed and notarised
make release           # tag the next version, push the tag, publish the release
make release TAG=v0.2.0
```

Before releasing, set `devVersion` in `cmd/twtxter/main.go` to the new
version and commit it; the script refuses to tag any other.
`make release` runs from a clean `main` that matches origin, runs the
tests, then makes and pushes the tag; goreleaser
([.goreleaser.yml](.goreleaser.yml)) builds the archives and publishes
them on git.mills.io. The notes are `docs/releases/<tag>.md` when there is
one (or the file `NOTES=<file>` names), else the commits since the last
tag. It needs `GITEA_TOKEN`, with the `write:repository` scope.

The macOS binaries are signed with a Developer ID and notarised by Apple,
which takes a few minutes. The signing files are wisp's:
`~/.config/wisp-signing/notary.env` (or `$SIGNING_DIR/notary.env`) names
the Developer ID `.p12` and an App Store Connect API key, and the `.p12`'s
password is in the login keychain as `wisp-developer-id-p12` (see
[scripts/release.sh](scripts/release.sh)). `UNSIGNED=1` releases without
them.

## License

MIT. See [LICENSE](LICENSE). The emoji shortcodes come from GitHub's
gemoji, also MIT: its notice is in
[emoji/gemoji.txt](emoji/gemoji.txt).
