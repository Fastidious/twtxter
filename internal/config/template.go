package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Template is the commented config file written on first run.
const Template = `# twtxter configuration — https://twtxt.dev
# Durations use Go syntax: "90s", "10m", "1h".

[me]
nick = {{nick}}
# The public URL of your feed. It is the "# url" used for twt hashes.
url = {{url}}
# Your local twtxt.txt: the source of truth that twtxter edits.
feed_file = {{feed_file}}

[publish]
# Runs after every change to your feed (post, edit, delete, follow,
# metadata, archive). Environment: TWTXTER_FEED_FILE, TWTXTER_FEED_DIR,
# TWTXTER_CHANGED_FILES, TWTXTER_ACTION, TWTXTER_TWT_HASH.
# Examples:
#   hook = 'rsync -az "$TWTXTER_FEED_FILE" me@host:/var/www/twtxt.txt'
# When the feed has a folder of its own (archives included), sync the folder:
#   hook = 'rsync -az "$TWTXTER_FEED_DIR/" me@host:/var/www/twtxt/'
# Or commit and push just the feed and its archives, in a git repository:
#   hook = 'cd "$TWTXTER_FEED_DIR" && git add twtxt*.txt && { git diff --cached --quiet -- twtxt*.txt || git commit -qm twtxt -- twtxt*.txt; } && git push -q'
# twtxter refuses $TWTXTER_FEED_DIR when the feed sits directly in your home
# folder, so a mistake can't publish everything in it.
hook = {{hook}}
timeout = "60s"
# Hold new twts and replies before publishing them, so you can still edit
# or delete them (before anyone sees or replies to them). Anything else you
# change meanwhile is published with them.
delay = false
delay_for = "3m"          # between 10s and 1h
stamp_client = true       # name twtxter and its version in your feed ("# client = ...")

[sync]
interval = "10m"          # minimum time between fetches of a feed
respect_refresh = true    # honor a feed's "# refresh" hint when longer
concurrency = 8
timeout = "20s"

[ui]
theme = "twtxter"         # twtxter | catppuccin | tokyonight | gruvbox | ansi | <file in themes/>
mode = "auto"             # auto | dark | light
timeline = "chronological" # chronological | grouped
thread_view = "tree"      # tree | flat
relative_time = true
mouse = true
mark_read = "on-select"   # on-select | explicit
soft_limit = 0            # composer length hint, e.g. 280; 0 shows a plain count
thread_ratio = 60         # % of the width for the reading pane; the list (inbox) gets the rest
preview_lines = 2         # lines of text previewed per list row (1-3)
show_domain = "always"    # show the feed's domain next to nicks: always | ambiguous | never
hide_bots = false

[spelling]
enabled = true            # underline misspelled words as you write; ctrl+l goes through them
languages = ["en_GB"]     # en_GB is built in; others are <name>.aff and <name>.dic in dictionaries/

[images]
protocol = "auto"         # auto | kitty | iterm2 | sixel | halfblock | identicon | none
avatars = true
inline_media = true

[notify]
toast = true
terminal = "auto"         # auto | osc9 | osc777 | osc99 | bell | off

[discovery]
peek = true               # fetch (anonymously) feeds that mention you or that your follows talk to
peek_interval = "1h"
max_peek_feeds = 200
local = true              # on a server with /etc/twtxter.conf: show everyone's feeds there (Discover, Local)

[archive]
enabled = true            # rotate old twts into archive feeds (Archive Feeds extension)
max_twts = 1000
keep = 100

# [[filters]]
# kind = "keyword"        # keyword | regex | feed
# value = "crypto"
# action = "hide"         # hide | dim

# [keys]
# reply = ["r"]
# quit = ["q", "ctrl+c"]
`

// feedTemplate is the file of a local feed that isn't config.toml's.
const feedTemplate = `# A local feed for twtxter, next to the accounts in config.toml. It takes
# nothing from [publish] and [archive] there; the other settings are shared.

[me]
nick = {{nick}}
# The public URL of your feed. It is the "# url" used for twt hashes.
url = {{url}}
# Your local twtxt.txt, in a folder no other feed uses.
feed_file = {{feed_file}}

[publish]
# Runs after every change to this feed: see config.toml.
hook = {{hook}}
`

func renderFeed(me Me, hook string) string { return fill(feedTemplate, me, hook) }

// Render fills the template.
func Render(me Me, hook string) string { return fill(Template, me, hook) }

func fill(template string, me Me, hook string) string {
	q := func(s string) string { return strconv.Quote(s) }
	r := strings.NewReplacer(
		"{{nick}}", q(me.Nick),
		"{{url}}", q(me.URL),
		"{{feed_file}}", q(me.FeedFile),
		"{{hook}}", q(hook),
	)
	return r.Replace(template)
}

// WriteNew writes a fresh config file, creating its directory. With a
// system file in use (see system.go) it holds only the identity and publish
// command given, so the system file's other settings stay in effect.
func WriteNew(path string, me Me, hook string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if sys := SystemFile(); sys != "" {
		lines := userFileHeader(sys)
		for _, kv := range [][2]string{{"nick", me.Nick}, {"url", me.URL}, {"feed_file", me.FeedFile}} {
			if kv[1] != "" {
				lines = setKey(lines, "me", kv[0], tomlString(kv[1]))
			}
		}
		if hook != "" {
			lines = setKey(lines, "publish", "hook", tomlString(hook))
		}
		return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
	}
	return os.WriteFile(path, []byte(Render(me, hook)), 0o644)
}
