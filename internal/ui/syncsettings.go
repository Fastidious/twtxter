package ui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
)

// Sync settings: how often feeds are fetched, edited from the TUI and saved
// into config.toml (in place). They apply without restarting: every feed's
// next fetch is counted again with the new intervals.

// rescheduledMsg reports that feeds were rescheduled with new intervals.
type rescheduledMsg struct{ err error }

// The choices of "Honor feeds' refresh hints".
const (
	hintsOff = "Off"
	hintsOn  = "On"
)

func (a *App) openSyncSettings() tea.Cmd {
	fm := &form{st: a.st, title: "Sync settings", width: min(76, a.width-4)}
	fm.intro = "How often twtxter fetches feeds, also while it's hidden in the background (" + a.keys.First(ActBackground) + "). " +
		a.keys.First(ActRefresh) + " still fetches every feed you follow at once. Saved to " + shortPath(a.cfg.Path) + "; applies right away."
	fm.addInput("Fetch feeds you follow every",
		"At least 1m, e.g. 10m or 1h. A feed that fails to load is tried less and less often, up to once a day, until it loads again.",
		"10m", config.FormatDuration(a.cfg.Sync.Interval.Duration))
	hints := hintsOff
	if a.cfg.Sync.RespectRefresh {
		hints = hintsOn
	}
	fm.addChoice("Honor feeds' refresh hints",
		"←→ switch. On: a feed that asks to be fetched less often (# refresh = seconds) waits that long instead, up to a day. Off: every feed is fetched at the interval above.",
		[]string{hintsOff, hintsOn}, hints)
	peekHint := "Feeds you don't follow that mention you or that your follows talk to: discovery fetches them anonymously for replies and suggestions. At least 10m, e.g. 1h."
	if !a.cfg.Discovery.Peek {
		peekHint += " Discovery is off ([discovery] peek = false), so this applies once you turn it on."
	}
	fm.addInput("Fetch discovered feeds every", peekHint, "1h", config.FormatDuration(a.cfg.Discovery.PeekInterval.Duration))
	fm.submit = func(v []string) (tea.Cmd, string) {
		d := config.Default()
		interval, ok := parseInterval(v[0], d.Sync.Interval.Duration, config.MinSyncInterval)
		if !ok {
			return nil, "The interval for feeds you follow must be at least 1m, like 10m"
		}
		peek, ok := parseInterval(v[2], d.Discovery.PeekInterval.Duration, config.MinPeekInterval)
		if !ok {
			return nil, "The interval for discovered feeds must be at least 10m, like 1h"
		}
		if a.cfg.Path == "" {
			return nil, "No config file to save to"
		}
		respect := v[1] == hintsOn
		if err := config.SetSync(a.cfg.Path, interval, respect, peek); err != nil {
			return nil, err.Error()
		}
		a.cfg.Sync.Interval = config.Duration{Duration: interval}
		a.cfg.Sync.RespectRefresh = respect
		a.cfg.Discovery.PeekInterval = config.Duration{Duration: peek}
		// The other local feeds start over, with these settings.
		a.unwatch(config.Account.Local)
		svc := a.svc
		return tea.Batch(a.watchOthers(), a.toast(toastOK, "Sync settings saved"), func() tea.Msg {
			return rescheduledMsg{svc.Reschedule()}
		}), ""
	}
	fm.start()
	a.overlays = append(a.overlays, &formOverlay{fm})
	return nil
}

// parseInterval reads a duration of at least lo; empty means def.
func parseInterval(s string, def, lo time.Duration) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return def, true
	}
	d, err := time.ParseDuration(s)
	return d, err == nil && d >= lo
}
