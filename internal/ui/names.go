package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/store"
)

// Nicks aren't unique in twtxt: two people may both be "xuu". Names are
// therefore shown with a handle — the feed's domain — following
// ui.show_domain. Headers always have room for it (it shrinks first when
// space is short); inline places (mentions, "re nick", the sidebar) only
// add it when a nick is actually ambiguous among known feeds.

// domainOf is a feed URL's host without "www." or port.
func domainOf(u string) string {
	return strings.TrimPrefix(store.HostNick(u), "www.")
}

// nickLess orders feeds by nick, whatever its case, then by address.
func nickLess(f, g *store.Feed) bool {
	if a, b := strings.ToLower(f.DisplayNick()), strings.ToLower(g.DisplayNick()); a != b {
		return a < b
	}
	return store.AddressLess(f.URL, g.URL)
}

// handle tells a feed apart: its domain, or host/path when another feed
// with the same nick lives on the same domain (e.g. a multi-user pod).
func (a *App) handle(nick, url string) string {
	d := domainOf(url)
	for _, o := range a.ix.SameNick(nick, url) {
		if domainOf(o) == d {
			return feedLabel(url)
		}
	}
	return d
}

// showHandle reports whether nick should carry its handle. inline places
// only show it for ambiguous nicks.
func (a *App) showHandle(nick, url string, inline bool) bool {
	return url != "" && a.wantHandle(len(a.ix.SameNick(nick, url)) > 0, inline)
}

// wantHandle applies ui.show_domain to a nick that is (or isn't) ambiguous.
func (a *App) wantHandle(ambiguous, inline bool) bool {
	switch a.cfg.UI.ShowDomain {
	case "never":
		return false
	case "ambiguous":
		return ambiguous
	}
	return !inline || ambiguous
}

// inlineName renders a nick for inline use: the nick, plus a faint
// "@handle" when it is ambiguous.
func (a *App) inlineName(nick, url string, style lipgloss.Style) string {
	s := style.Render(nick)
	if a.showHandle(nick, url, true) {
		s += a.st.faint.Render("@" + a.handle(nick, url))
	}
	return s
}

// followName renders a nick in the Following list: the nick, plus a faint
// "@handle" when another feed you follow uses it. Feeds you don't follow
// aren't listed there, so they don't count.
func (a *App) followName(nick, url string, style lipgloss.Style) string {
	s := style.Render(nick)
	if url != "" && a.wantHandle(len(a.ix.SameNickFollowed(nick, url)) > 0, true) {
		s += a.st.faint.Render("@" + a.handle(nick, url))
	}
	return s
}

// nameHeader lays out "nick handle suffix" within avail cells. The nick is
// never cut; the handle shrinks (or disappears) first, then the suffix is
// dropped.
func (a *App) nameHeader(nick, url string, nickStyle lipgloss.Style, suffix string, avail int) string {
	name := nickStyle.Render(nick)
	nw := ansi.StringWidth(name)
	sw := 0
	if suffix != "" {
		sw = 1 + ansi.StringWidth(suffix)
	}
	if nw+sw > avail {
		suffix, sw = "", 0
	}
	out := name
	if a.showHandle(nick, url, false) {
		h := a.handle(nick, url)
		room := avail - nw - sw - 1
		if room >= 5 {
			if ansi.StringWidth(h) > room {
				h = ansi.Truncate(h, room, "…")
			}
			out += " " + a.st.faint.Render(h)
		}
	}
	if suffix != "" {
		out += " " + suffix
	}
	return out
}

// authorNick is the display nick of a twt's author.
func (a *App) authorNick(t *store.Twt) string {
	if f := a.ix.Feed(t); f != nil {
		return f.DisplayNick()
	}
	return t.Nick
}
