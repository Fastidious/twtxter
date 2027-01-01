# twtxter

A terminal client for [twtxt](https://twtxt.dev), the decentralised microblog made of plain text files. Built with Bubble Tea v2.

![twtxter: the sidebar with views and followed feeds, the timeline of conversations, and a reply thread drawn as a tree in the reading pane](assets/screenshot.png)

## Contents

- [Features](#features)
- [Install](#install)
  - [First run](#first-run)
  - [Coming from twtxt](#coming-from-twtxt)
  - [Files](#files)
- [On a pod](#on-a-pod)
  - [Several accounts](#several-accounts)
- [On a shared server](#on-a-shared-server)
  - [Setting it up](#setting-it-up)
  - [Everyone on the server](#everyone-on-the-server)
- [Publishing](#publishing)
  - [Delaying new twts](#delaying-new-twts)
  - [Archiving](#archiving)
  - [Safety check](#safety-check)
  - [Hooks](#hooks)
- [Keys](#keys)
- [In the background](#in-the-background)
- [Configuration](#configuration)
  - [Filters](#filters)
  - [Custom themes](#custom-themes)
- [Privacy](#privacy)
  - [Gemini certificates](#gemini-certificates)
- [Development](#development)
  - [Releasing](#releasing)
- [License](#license)

## Features

### Reading

- **Inbox layout:** a sidebar, a narrow list of compact rows (who, when, a preview) and a wide reading pane for the full twt and its conversation, like mail. It collapses to an icon rail below 140 columns and to one pane below 100. `ctrl+b` hides the sidebar, and the choice is remembered.
- **Unread tracking:** read state persists, a "N new since you left" divider marks where you stopped, and `␣` jumps to the next unread twt. A feed's history isn't news: on a feed's first fetch, only its replies and mentions to you from the last 7 days start unread.
- **Mentions** from any feed, followed or not, with toasts and terminal notifications (OSC 9, 777 or 99, or a bell).
- **Unambiguous names:** nicks aren't unique, so authors show with their domain (`xuu xuu.example`). Inline, the domain appears only when two known feeds share a nick (`@xuu@pod.example`), and the composer never guesses which one a typed `@xuu` means.
- **Markdown** (the yarn subset): **bold**, _italic_, `code`, code blocks, quotes, lists, links and images. Links are numbered, opened with `o`, and clickable (OSC 8).
- **Images everywhere:** Kitty graphics in kitty and Ghostty, half-blocks elsewhere, and iTerm2 or Sixel in the image viewer (`i`) where supported. Feeds without an avatar get a generated pixel-art one in the author's colors.
- **Search** (FTS5) by words, exact #tags, `from:nick` and dates (`7 Dec 2025`, `Nov 2024`, `2024`, `since Nov 2024`, `before 2025`), bookmarks, mutes, keyword and regex filters, and a timeline grouped by conversation (`g`).

### Threads

Replies follow the twtxt convention, so they thread the same way whichever client wrote them.

- `r` replies in conversation: the reply carries the subject of the twt it answers and an @-mention of its author, and sits next to that twt in time order. The composer hides the subject and starts with the `@nick`, which you can write on from (`@nick, that looks great!`) or delete.
- `r` on a reply (not the conversation's first twt) adds a `> ` quote of its first two lines after `@nick, re:`, with images and code quoted as `[image]` and the code's first line. Timeline previews leave quotes out.
- `R` branches off a sub-thread whose subject is that twt: the only reply that nests a level deeper, in every client.
- Replies are drawn as a tree with guide rails. Branches deeper than four levels collapse into a row you zoom into, with breadcrumbs, and the twt you picked is always unfolded and highlighted.
- `+`/`-` folds replies, `t` switches to a flat, chronological view, `z` maximizes the pane.

### Discovery

- Feeds your follows follow are suggested, ranked by how many of them share each.
- Feeds that mention you or talk in your threads are fetched as anonymous "peeks", and missing conversation starts are looked up.
- [On a shared server](#on-a-shared-server), everyone's feed there is suggested too, and a Local view shows what they all write.

### Feeds and accounts

- **Web, Gemini and Gopher:** `https://`, `gemini://` and `gopher://` feeds alike, avatars and images included. Gemini certificates are trusted on first use ([Gemini certificates](#gemini-certificates)). Neither protocol has conditional requests, so twtxter skips the work when a download hasn't changed.
- **Your feed stays a plain file:** post, reply, edit, delete, follow (as `# follow` lines in your feed) and edit metadata. A publish hook you choose uploads it after each change ([Publishing](#publishing)). Each save stamps `# client = twtxter/<version>`, unless you turn that off: **Client** in the metadata form (`M`).
- **Or an account on a pod:** a [twtxter-web](https://git.mills.io/fastidious/twtxter-web) pod such as twtxter.com, the same as on the web ([On a pod](#on-a-pod)).
- **Several accounts:** any number of local feeds and pod accounts, with `a` to switch between them ([Several accounts](#several-accounts)).
- **All current twtxt.dev extensions:** Twt Hash v1 and v2 (the v2 epoch is 2026‑07‑01), Twt Subject, Multiline (U+2028), Metadata, the multi-user User-Agent, and Archive Feeds, both reading `# prev` chains and rotating your own feed. The deprecated Hash Tag is rendered only.
- **Configurable:** TOML config, every key remappable, five built-in themes plus your own, and light and dark detection.

## Install

Download the archive for your system from the [releases](https://git.mills.io/fastidious/twtxter/releases) (macOS, Linux and FreeBSD, amd64 and arm64), check it against the checksums file, and put `twtxter` on your PATH. The macOS binaries are signed and notarised.

Or, with Go 1.27.4 or later:

```sh
go install git.mills.io/fastidious/twtxter/cmd/twtxter@latest
```

Or from a clone: `make install` (or `make build`, for `bin/twtxter`).

Flags: `--config path`, `--account name` (`nick@host`, or `local`: see [Several accounts](#several-accounts)), `--debug` (writes `debug.log` to the data directory), `--version`.

### First run

twtxter asks for your feed's public URL and where to keep your local `twtxt.txt`, then looks for your feed:

- **A local file** that exists is used as is.
- **A feed published at the URL** (https, http, Gemini or Gopher) is imported, with its archives (the `# prev` chain), and your nick is taken from it.
- **A new, empty feed** is offered straight away only when the server says nothing is there. If the URL can't be read (offline, a timeout, an error page), `enter` tries again and `ctrl+n` starts a new feed anyway, since publishing it would replace what's there.

A feed that's on a pod can't be a local one too: twtxter says which pod it's on, and offers to connect to it ([Several accounts](#several-accounts)).

Then it asks for your nick and an optional publish command. If your feed file later goes missing (say, the config was copied to another machine), twtxter fetches it back from your URL, archives included, before starting.

### Coming from twtxt

The first run reads the original [twtxt](https://twtxt.readthedocs.io) client's configuration (`~/.config/twtxt/config`, or `~/Library/Application Support/twtxt/config` on macOS):

- Your URL, nick and `post_tweet_hook` fill in the forms, with `"$TWTXTER_FEED_FILE"` for `{twtfile}`.
- It offers to follow the feeds in `[following]`. twtxter keeps follows in your feed as `# follow` lines, so they become public once you publish.
- Your feed gets a folder of its own (`~/twtxt/twtxt.txt`), leaving `~/twtxt.txt` to twtxt. If your published feed can't be fetched, twtxter offers to start from a copy of `~/twtxt.txt`.

Later, the palette's "Import follows…" reads feeds from a file or URL: twtxt's configuration, a feed's `# follow` lines, or `nick url` lines (txtnish's `following`, twet's `following:`). It follows the new ones in one publish.

### Files

XDG locations, also on macOS:

| What | Where |
|---|---|
| Config | `~/.config/twtxter/config.toml` |
| Accounts after the first local feed and the first on a pod | `~/.config/twtxter/accounts/<nick>@<host>.toml` |
| Custom themes | `~/.config/twtxter/themes/*.toml` |
| Spelling dictionaries and the words you added | `~/.config/twtxter/dictionaries/` |
| Database (cache, read state, bookmarks) | `~/.local/share/twtxter/twtxter.db` |
| The same for each further local feed | `~/.local/share/twtxter/feeds/<nick>@<host>/twtxter.db` |
| The accounts used last | `~/.local/share/twtxter/recent-accounts.json` |
| A pod account: its copy, and its access token | `~/.local/share/twtxter/pods/<pod>-<nick>/` |
| Image cache | `~/.cache/twtxter/media` |

## On a pod

A pod is a website running twtxter-web that keeps your feed for you. twtxter can show your account there instead of a local feed file. Choose "On a pod" on the first run, or "Connect to a pod…" in the palette:

1. Type the pod's address, such as `twtxter.com`.
2. Open the link twtxter shows, on any device, and sign in.
3. Check the code matches, and approve. twtxter never sees your password.

twtxter copies the account and keeps it up to date while open:

- **One account in both places:** the timeline, unread twts, bookmarks, mutes, filters and follows are the pod's. Your `config.toml` filters apply too; the theme and layout stay this computer's.
- **Pod view (`8`):** what everyone on the pod writes, followed or not. It opens as a plain list whatever `ui.timeline` says; `g` groups it until you open it again.
- **Posting:** twts, replies, edits and deletions go to the pod, which publishes them. With a publishing delay set on the pod, the status bar counts down and `P` publishes at once.
- **Offline:** everything copied stays readable and searchable. Read marks, bookmarks and mutes are sent when the pod is back. Posting, editing and following need the pod: what can't be sent comes back to retry or keep as a draft.
- **Your profile (`M`):** description, links and, with twtxterd v0.3.5 or later, whether the pod names its software in your feed (**Client**). The avatar and the rest are in the pod's settings.

Your local feed is left alone meanwhile: `[me]`, `[publish]` and the feed file stay as they are, and no hook runs.

"Disconnect…" in the palette removes the open account from this computer and opens the one used before it. For a computer you no longer have, disconnect it under Connected apps in the pod's settings.

The pod needs twtxter-web v0.1.52 or later.

### Several accounts

twtxter can have any number of local feeds and pod accounts, also several on one pod. `a` lists them: `↑` `↓` and `⏎`, or `1`…`9`, open one, and `d` removes one. The status bar and the composer say whose account it is, and the palette has "Switch to…" for each.

- **Adding one:** "Add a pod account…" and "Set up a local feed…" in the list. For a second account on the same pod, open the link in a browser signed in as that account.
- **Removing one** never deletes a feed. For a local feed, twtxter forgets its settings: the feed file stays, and so does what's published. For a pod account, `d` is "Disconnect…".
- **One is open at a time, and all of them sync,** also in the background after `ctrl+z`. The list and the palette show how much is unread in each, the status bar how much there is in the others (`14 unread elsewhere (a)`), and a mention in any of them notifies, with the account's name. A local feed whose file is missing waits until it's back.
- **Only the open account publishes.** Should something in another one still wait to be published (after `ctrl+c`, say), it waits until you open that account.
- **Switching** sends or publishes what's waiting first, as quitting does. If your local feed can't be published, twtxter stays on it and says why. Each account keeps its own unsent draft.
- **Starting** opens the account used last. `twtxter --account ada@example.com` (or just `ada`, when only one account has that nick) opens another. `--account local` is the local feed in `config.toml`, or your only one.
- **Each local feed is on its own:** its file, follows, read marks, bookmarks, publish command, delay and archiving. A feed never runs another one's publish command. Setup refuses an address, a feed file or a folder that another feed here has: archives have the same names in every folder, and a publish command can upload the whole folder.
- **A feed on a pod isn't opened as a local feed too:** both would publish it, each without the other's changes. twtxter says which pod it's on, and `d` removes what's left of it here. It isn't synced either. twtxter looks this up when you switch to the local feed or set one up, not at every start; when it can't look (say, offline), a local feed you already have still opens.

The first local feed is `[me]` in `config.toml`, with `[publish]` and `[archive]`, and the first pod account is `[pod]`. Each further one has a file in `accounts/` with the same tables: `[pod]`, or `[me]`, `[publish]` and `[archive]`, where what's left out has its default, not what `config.toml` says. Filters, keys, theme and the other settings in `config.toml` are shared by all accounts.

## On a shared server

On a server where many people have accounts (a tilde, a pubnix), the administrator can set twtxter up for everyone at once. Each user then just runs `twtxter`: no setup, and no publish command, because the web server serves each feed file as it is.

### Setting it up

Put the server's layout in `/etc/twtxter.conf` (or `/usr/local/etc/twtxter.conf`):

```toml
[me]
nick = "%user"                            # the default
feed_file = "%home/public_html/twtxt.txt"
url = "https://example.com/~%user/%twtxt"
```

In `[me]`, `%user` is the login name, `%home` the home folder and `%twtxt` the feed file's name. Anything else after a `%` is left alone. Paths and URLs can't use the nick: renaming yourself would move your feed and change your twt hashes.

- **Server-wide defaults:** the file takes every other `config.toml` setting too. A user's own `config.toml` overrides it setting by setting, and is only created when they change a setting, holding just that one. A user with their own `[me]` uses their own feed.
- **First run:** twtxter creates the feed file and any missing folder, readable by everyone whatever the umask, then checks the feed is online at its URL. If not, it says why when it can tell, often a home folder the web server can't enter (`chmod o+x ~` lets it in without listing it).
- **Trust:** twtxter ignores, with a warning, a system file another user could change (not owned by root or you, or writable by group or others): a publish command in it would run as every user.

### Everyone on the server

twtxter lists the server's accounts (`getent passwd`, or `/etc/passwd`, user IDs 1000 and up). Each one whose feed file, per `[me]`, exists and isn't empty has a local feed:

- **Local view (`8`):** what everyone on the server writes, you included, followed or not, newest first. Like the Pod view, it opens as a plain list and `g` groups it. The Timeline stays your follows.
- **Discover (`5`):** local feeds you don't follow are suggested, marked "on" the server, after the ones your follows follow; the latest to post first.

Local feeds are fetched anonymously from their public URLs, on `sync.interval`, and don't count against `discovery.max_peek_feeds`. A feed is local only by the URL it's fetched from, so a feed elsewhere can't claim a local URL to get in. Accounts are listed again every 10 minutes. `discovery.local = false` turns all this off.

## Publishing

For a feed in a file on your computer. [On a pod](#on-a-pod), the pod publishes it; [on a shared server](#on-a-shared-server), the web server does.

Your local `twtxt.txt` is the source of truth. Every change:

1. **Writes the file atomically** (a temp file renamed into place), keeping line order and hand-added comments.
2. **Runs your `[publish] hook`** with `sh -c`, in the feed's folder.
3. **Shows the result:** `publishing…` while it runs. A failure shows the command's output, and `⇡ unpublished` stays until a publish succeeds (`P` retries).

Without a hook, changes are only saved locally (you're reminded once).

### Delaying new twts

With `[publish] delay = true`, a new twt or reply is saved at once (marked `◷ not published yet`) but published only after `delay_for` (3m by default, 10s to 1h), so you can still edit or delete it before anyone sees it.

```toml
[publish]
delay = true
delay_for = "3m"
```

- The status bar counts down (`◷ publishing in 2m 41s`); `P` publishes now.
- Other changes meanwhile (an edit, a follow) wait too, since publishing them would publish the held twt. A new twt or reply, or an edit of a held one, restarts the wait; deleting the held twt publishes at once. Twts keep the time you wrote them.
- Quitting publishes first, and if that fails twtxter stays open with the error (`q` again quits). `ctrl+z` leaves the countdown to the background twtxter.

### Archiving

When your feed grows past `archive.max_twts`, a post writes its oldest twts into `twtxt-YYYY-MM-DD.txt` next to it, and each publish lists that file in `$TWTXTER_CHANGED_FILES` until it's online. Only then does twtxter remove those twts from your feed, point `# prev` at the archive and publish again, so your feed never links to a missing archive. A hook that uploads only the feed file leaves archiving waiting (it says so once a session): upload the folder or the changed files instead. Change whether archiving is enabled and its limits in **Publishing settings…**; turning it off also drops an archive that isn't online yet, leaving your feed whole and the file where it is. Archiving applies only to a local feed, not while connected to a pod.

### Safety check

twtxter won't replace your published feed with a much smaller one without asking. Before the hook runs, it compares your local feed (twts, follows, and archived twts) with what it last published; if more than half (and at least 5 entries) would go, it asks "Publish anyway?". With no record of a publish (a new install, another machine, a changed URL), it fetches your published feed once to compare.

### Hooks

The hook's environment:

| Variable | Value |
|---|---|
| `TWTXTER_FEED_FILE` | absolute path of your feed |
| `TWTXTER_FEED_DIR` | its folder |
| `TWTXTER_CHANGED_FILES` | changed files, one per line (archives included) |
| `TWTXTER_ACTION` | `post`, `edit`, `delete`, `follow`, `unfollow`, `metadata`, `archive`, or `test` |
| `TWTXTER_TWT_HASH` | hash of the affected twt, if any |

Recipes:

```toml
[publish]
# just the feed file (archiving then waits: see Archiving)
hook = 'rsync -az "$TWTXTER_FEED_FILE" me@example.com:/var/www/twtxt.txt'

# a feed with a folder of its own: sync the folder, archives included
hook = 'rsync -az "$TWTXTER_FEED_DIR/" me@example.com:/var/www/twtxt/'

# just what changed
hook = 'echo "$TWTXTER_CHANGED_FILES" | xargs -I{} scp {} me@example.com:/var/www/twtxt/'

# a git repository served by GitHub/Codeberg Pages: commits just the feed
# (twtxt.txt here) and its archives, and still pushes if the last push failed
hook = 'cd "$TWTXTER_FEED_DIR" && git add twtxt*.txt && { git diff --cached --quiet -- twtxt*.txt || git commit -qm "twtxt: $TWTXTER_ACTION" -- twtxt*.txt; } && git push -q'
```

The outer single quotes are `config.toml`'s. In the app's forms, enter the command without them.

Guards against accidents:

- **A feed directly in your home folder (or `/`):** commands using `$TWTXTER_FEED_DIR` are refused, and the rest run in an empty folder, so nothing around your feed gets published.
- **Timeouts:** a timed-out hook is stopped with everything it started.
- **No terminal:** hooks run detached, so `ssh` or `git` fail instead of waiting on a hidden password prompt. Use keys (and `ssh-agent`).

To change the hook in the app, choose **Publishing settings…** in the palette (`ctrl+p`): edit the command, timeout, delay and [archiving](#archiving), `ctrl+t` runs the command as typed (for real, with `TWTXTER_ACTION=test`) and shows its output, and `ctrl+s` saves to `config.toml`, keeping your comments, with immediate effect.

## Keys

The defaults use arrows and mnemonics. `?` lists them all, and `ctrl+p` (or `:`) opens a command palette of everything you can do right now, grouped by task and filtered as you type.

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
| | | | | `a` | [accounts](#several-accounts): switch, add or remove one |
| | | | | `A` `T` `B` `L` | mark this view as read, next theme, hide bots, load archive |
| | | | | `ctrl+z` | hide, keep syncing in the background |

In the reading pane, `↑` `↓` `PgUp` `PgDn` and the mouse wheel scroll through a twt taller than the pane, such as one with many photos, before moving to the next one; the pane's title shows `↓ more` while some of it is still out of view.

In the composer:

- `⏎` inserts a line break (stored as U+2028), `ctrl+s` sends, and `esc` keeps a new twt as a draft.
- `ctrl+o` makes the box bigger, up to most of the window, and smaller again. It stays that way until you quit.
- `ctrl+e` opens `$VISUAL` (or `$EDITOR`, or `vi`).
- Misspelled words are underlined, and `ctrl+l` (or `F7`) goes through them with a menu of suggestions: see [Spelling](#spelling).
- `@` completes the feeds you follow.
- `:` and the start of a shortcode or an emoji's name suggest emoji (`:gri` offers 😀 😁 😬, `:loud` finds 😭); `tab` or `⏎` picks one, and a complete shortcode like `:tada:` becomes 🎉 at its closing colon.

Rebind anything in the config, with the action names in [`internal/ui/keys.go`](internal/ui/keys.go):

```toml
[keys]
reply = ["r", "ctrl+r"]   # keys claimed here are removed from other actions
refresh = ["f5"]
```

### Spelling

Misspelled words are underlined as you write. `ctrl+l` opens a menu on the one at the cursor, or the next one: `↑` `↓` and `⏎` pick a suggestion, add the word to your dictionary or ignore it in this twt, `ctrl+l` again goes to the next word, and `esc` closes it. Nothing leaves your computer.

Mentions, links, hashtags, code, quotes, the nicks of those you follow and words with capitals inside (`GitHub`, `HTTP`) aren't checked.

British English (`en_GB`, with "-ise") is built in. For another language, put its [Hunspell](https://hunspell.github.io) dictionary, a `.aff` and a `.dic` file, in `~/.config/twtxter/dictionaries/` ([LibreOffice has many](https://github.com/LibreOffice/dictionaries)) and name it in the config:

```toml
[spelling]
languages = ["en_GB", "es_ES"]   # es_ES.aff and es_ES.dic; a word is right if it's in any of them
```

Dictionaries installed on the system in `/usr/share/hunspell` work by name too. A `.dic` file alone is a plain list of words, one per line, and an `en_GB.dic` of yours replaces the built-in one. The words you add are in `personal.txt` in the same folder, one per line. Changes to these files are read when twtxter starts.

## In the background

`ctrl+z` hides twtxter without stopping it: your shell gets the terminal back, and a twtxter in the background keeps syncing and prints a line for each new twt and mention (mentions also notify). A burst shows five lines and how many more there were.

```
[twtxter] 14:03 lyse: Shipped the new tt2 release with…
[twtxter] 14:05 prologic mentioned you: @me nice avatars…
```

With [several accounts](#several-accounts), all of them sync. A twt in two of your timelines is printed once, and a mention says which account it's for (`prologic mentioned ada@example.com: …`).

Run `twtxter` to open it again: that stops the background one, and a toast says what arrived. It also stops when the terminal closes. Hiding needs a shell to return to, so it isn't offered when twtxter is a window's or tmux pane's only command.

## Configuration

twtxter writes a commented `config.toml` on the first run (not [on a shared server](#on-a-shared-server) set up for it). Unknown keys and invalid values are reported in the app and fall back to their defaults; a broken file is reported with its line and column.

| Setting | Default | Meaning |
|---|---|---|
| `me.nick`, `me.url`, `me.feed_file` | — | your nick, public URL (used for twt hashes) and local file. Further feeds have a file each in `accounts/` ([Several accounts](#several-accounts)) |
| `pod.url`, `pod.nick` | — | a [pod](#on-a-pod) account, written by connecting and removed by disconnecting. Further ones have a file each in `accounts/`, with the same `[pod]` table ([Several accounts](#several-accounts)) |
| `publish.hook`, `publish.timeout` | `""`, `"60s"` | see [Publishing](#publishing) |
| `publish.delay`, `publish.delay_for` | `false`, `"3m"` | see [Delaying new twts](#delaying-new-twts) |
| `publish.stamp_client` | `true` | write `# client = twtxter/<version>` into your feed file with each save. `false` removes that line on the next save. **Client** in the metadata form (`M`) switches it and saves your feed at once. [On a pod](#on-a-pod), the pod writes the line and has its own setting |
| `sync.interval` | `"10m"` | minimum time between fetches of a feed (at least `1m`). The palette's "Sync settings…" changes it, `sync.respect_refresh` and `discovery.peek_interval` without a restart |
| `sync.respect_refresh` | `true` | honor a feed's longer `# refresh` (up to a day) |
| `sync.concurrency`, `sync.timeout` | `8`, `"20s"` | parallel fetches and per-request timeout |
| `ui.theme` | `"twtxter"` | `twtxter`, `catppuccin`, `tokyonight`, `gruvbox`, `ansi` or a custom theme. `T` or the palette saves it here |
| `ui.mode` | `"auto"` | `auto` follows the terminal background; `dark`, `light` |
| `ui.timeline` | `"chronological"` | or `grouped`. `g` switches for the session; the palette's "Always open the timeline …" saves it |
| `ui.thread_view` | `"tree"` | or `flat`. `t` switches for the session; the palette's "Always show threads …" saves it |
| `ui.mark_read` | `"on-select"` | a twt is read once selected (for a conversation, the twt it opens at); or `explicit` (only `u` and `A`) |
| `ui.soft_limit` | `0` | composer length hint, e.g. `280`; `0` shows a plain count |
| `ui.mouse`, `ui.relative_time` | `true`, `true` | |
| `ui.hide_bots` | `false` | hide bot and RSS-bridge feeds. `B` or the palette switches and saves it |
| `ui.sidebar_width`, `ui.thread_ratio` | `26`, `60` | layout: the reading pane's percentage of the width |
| `ui.preview_lines` | `2` | preview lines per list row (1–3) |
| `ui.show_domain` | `"always"` | the domain next to nicks: `always`, `ambiguous` (when two known feeds share a nick) or `never` |
| `spelling.enabled`, `spelling.languages` | `true`, `["en_GB"]` | check the spelling as you write, and with which dictionaries (see [Spelling](#spelling)) |
| `images.protocol` | `"auto"` | `kitty`, `iterm2`, `sixel`, `halfblock`, `identicon` (generated avatars only, nothing fetched) or `none` |
| `images.avatars`, `images.inline_media` | `true`, `true` | |
| `notify.toast`, `notify.terminal` | `true`, `"auto"` | terminal: `osc9`, `osc777`, `osc99`, `bell`, `off` |
| `discovery.peek` | `true` | anonymously fetch feeds that mention you or that your follows talk to |
| `discovery.peek_interval`, `discovery.max_peek_feeds` | `"1h"`, `200` | the interval is at least `10m` |
| `discovery.local` | `true` | [on a shared server](#everyone-on-the-server), suggest everyone's feed and show the Local view |
| `archive.enabled`, `archive.max_twts`, `archive.keep` | `true`, `1000`, `100` | move your oldest twts into archives once published (see [Archiving](#archiving)) |

### Filters

Filters hide or dim twts:

```toml
[[filters]]
kind = "keyword"     # keyword | regex | feed
value = "crypto"
action = "hide"      # hide | dim
```

### Custom themes

Create `~/.config/twtxter/themes/mine.toml` and set `ui.theme = "mine"`. Colors you don't set come from `base`.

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

The colors are `text`, `muted`, `faint`, `accent`, `accent_soft`, `border`, `border_focus`, `surface_sel` (`"none"` for no selection background), `unread`, `mention`, `warn`, `error`, `success`, `link`, `code`, `code_bg` and `on_accent`.

## Privacy

- **Feeds you follow** are fetched with `twtxter/VERSION (+your-url; @your-nick)`, the twtxt convention that lets feed owners see their followers.
- **Peek fetches** (discovery, mentions, missing thread parents, a shared server's feeds) send only `twtxter/VERSION`, so you don't appear as a follower.
- **Gemini and Gopher** requests carry only the URL, so owners there can't see you as a follower.
- **On a pod**, the pod fetches the feeds; twtxter talks to the pod (`https` only) and to image hosts. Its access token is in a file only you can read, never in `config.toml`, and can't change your password or passkeys or administer the pod.

### Gemini certificates

Most Gemini servers use self-signed certificates, so twtxter trusts them the way SSH trusts host keys: it remembers a capsule's public key on first connection and refuses a different one later.

- A changed certificate shows **⚠ certificate changed** in Feeds. `⏎` on it compares the trusted and new fingerprints and lets you trust the new one; until then its feeds aren't read.
- A new certificate is accepted without asking when the trusted one has expired, or when a certificate authority your system trusts signed it for that host.

The fingerprint is the SHA-256 of the certificate's public key. To check one:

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

`make demo` serves the fixture feeds with `tools/fixtureserver` and runs twtxter with its own config, data and cache folders, so your real data is never touched.

To try a shared server's setup without root, build with `-ldflags "-X git.mills.io/fastidious/twtxter/internal/config.systemFile=<conf> -X git.mills.io/fastidious/twtxter/internal/core.passwdFile=<passwd>"`: they stand in for `/etc/twtxter.conf` and the user database.

| Package | Role |
|---|---|
| `twtxt` | the spec: parsing, hashing, metadata, the text tokenizer, the line-preserving feed writer, archive rotation and User-Agents (no I/O) |
| `internal/store` | SQLite (pure Go) with FTS5 |
| `fetch` | HTTP(S) (conditional), Gemini (with certificate pinning) and Gopher; `fetch/fetchtest` runs Gemini and Gopher servers for tests |
| `internal/core` | sync, the in-memory index, threads, discovery and publishing, for a local feed or a pod account |
| `internal/pod` | the twtxter-web pod client; `internal/pod/podtest` is an in-memory pod for tests |
| `imagecache` | a disk cache of images, revalidated daily, decoded within a 40-megapixel limit |
| `avatar` | the pixel-art avatar of a feed without one, and the seed of every author color |
| `internal/media` | terminal probing and image rendering |
| `emoji` | emoji shortcodes from GitHub's [gemoji](https://github.com/github/gemoji) (`go generate ./emoji` refreshes them) |
| `spell` | spell checking with Hunspell dictionaries, and the British English one from [SCOWL](http://wordlist.aspell.net) (`go generate ./spell` fetches it) |
| `internal/ui` | Bubble Tea models |

### Releasing

```sh
make snapshot          # every release archive into dist/, nothing published
make snapshot-signed   # the same, with the macOS binaries signed and notarised
make release           # tag the next version, push the tag, publish the release
make release TAG=v0.2.0
```

- **Before:** set `devVersion` in `cmd/twtxter/main.go` to the new version and commit it; the script refuses to tag any other.
- **What it does:** from a clean `main` matching origin, it runs the tests, tags and pushes, then goreleaser ([.goreleaser.yml](.goreleaser.yml)) builds and publishes the archives on git.mills.io. It needs `GITEA_TOKEN` with the `write:repository` scope.
- **Notes:** `docs/releases/<tag>.md` if it exists (or the file `NOTES=<file>` names), else the commits since the last tag.
- **Signing:** the macOS binaries are signed with a Developer ID and notarised by Apple (a few minutes), with wisp's signing files: `~/.config/wisp-signing/notary.env` (or `$SIGNING_DIR/notary.env`) names the `.p12` and an App Store Connect API key, and the `.p12`'s password is in the login keychain as `wisp-developer-id-p12` (see [scripts/release.sh](scripts/release.sh)). `UNSIGNED=1` skips signing.

## License

MIT. See [LICENSE](LICENSE). The emoji shortcodes come from GitHub's gemoji, also MIT: its notice is in [emoji/gemoji.txt](emoji/gemoji.txt). The British English dictionary comes from SCOWL, under the permissive licences in [spell/README_en_GB-ise.txt](spell/README_en_GB-ise.txt).
