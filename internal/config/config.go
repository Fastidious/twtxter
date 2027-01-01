// Package config loads and validates twtxter's TOML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// Duration is a time.Duration that reads "10m"-style strings from TOML.
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

func dur(d time.Duration) Duration { return Duration{d} }

// Me identifies the user and their feed.
type Me struct {
	Nick     string `toml:"nick"`
	URL      string `toml:"url"`
	FeedFile string `toml:"feed_file"`
}

// Pod is the account on a twtxter-web pod that twtxter is connected to, in
// place of the local feed: your twts, follows and marks are the pod's.
type Pod struct {
	URL  string `toml:"url"`
	Nick string `toml:"nick"`
}

type Publish struct {
	Hook    string   `toml:"hook"`
	Timeout Duration `toml:"timeout"`
	// Delay holds new twts and replies for DelayFor before publishing, so
	// they can still be edited or deleted before anyone sees them.
	Delay    bool     `toml:"delay"`
	DelayFor Duration `toml:"delay_for"`
	// StampClient writes "# client = twtxter/<version>" into your feed with
	// each save.
	StampClient bool `toml:"stamp_client"`
}

// Bounds of publish.delay_for.
const (
	MinDelay = 10 * time.Second
	MaxDelay = time.Hour
)

// The shortest waits between fetches of a feed: one you follow, and one
// discovery peeks at. Shorter ones in the config are raised to these.
const (
	MinSyncInterval = time.Minute
	MinPeekInterval = 10 * time.Minute
)

type Sync struct {
	Interval       Duration `toml:"interval"`
	Concurrency    int      `toml:"concurrency"`
	Timeout        Duration `toml:"timeout"`
	RespectRefresh bool     `toml:"respect_refresh"`
	MaxFeedBytes   int64    `toml:"max_feed_bytes"`
}

type UI struct {
	Theme        string `toml:"theme"`
	Mode         string `toml:"mode"`        // auto | dark | light
	Timeline     string `toml:"timeline"`    // chronological | grouped
	ThreadView   string `toml:"thread_view"` // tree | flat
	RelativeTime bool   `toml:"relative_time"`
	Mouse        bool   `toml:"mouse"`
	MarkRead     string `toml:"mark_read"` // on-select | explicit
	SoftLimit    int    `toml:"soft_limit"`
	SidebarWidth int    `toml:"sidebar_width"`
	ThreadRatio  int    `toml:"thread_ratio"`  // percent of the width for the reading (thread) pane
	PreviewLines int    `toml:"preview_lines"` // lines of text previewed per row in the list
	ShowDomain   string `toml:"show_domain"`   // always | ambiguous | never
	HideBots     bool   `toml:"hide_bots"`
}

// Spelling is the spell checking in the composer.
type Spelling struct {
	Enabled bool `toml:"enabled"`
	// Languages name the dictionaries: a word is right if it's in any.
	Languages []string `toml:"languages"`
}

type Images struct {
	Protocol    string `toml:"protocol"` // auto | kitty | iterm2 | sixel | halfblock | identicon | none
	Avatars     bool   `toml:"avatars"`
	InlineMedia bool   `toml:"inline_media"`
	MaxBytes    int64  `toml:"max_bytes"`
}

type Notify struct {
	Toast    bool   `toml:"toast"`
	Terminal string `toml:"terminal"` // auto | osc9 | osc777 | osc99 | bell | off
}

type Discovery struct {
	Peek         bool     `toml:"peek"`
	PeekInterval Duration `toml:"peek_interval"`
	MaxPeekFeeds int      `toml:"max_peek_feeds"`
	// Local shows the feeds of everyone on this server, when a system file
	// says where they are (see system.go).
	Local bool `toml:"local"`
}

type Archive struct {
	Enabled bool `toml:"enabled"`
	MaxTwts int  `toml:"max_twts"`
	Keep    int  `toml:"keep"`
}

// Filter hides or dims matching twts.
type Filter struct {
	Kind   string `toml:"kind"`   // keyword | regex | feed
	Value  string `toml:"value"`  // the keyword, pattern or feed URL
	Action string `toml:"action"` // hide | dim

	re *regexp.Regexp
}

// Regexp returns the compiled pattern of a regex filter.
func (f *Filter) Regexp() *regexp.Regexp { return f.re }

func (f *Filter) compile() (err error) {
	if f.Kind == "regex" {
		f.re, err = regexp.Compile(f.Value)
	}
	return err
}

// NewFilter is a filter that doesn't come from the config file.
func NewFilter(kind, value, action string) (Filter, error) {
	f := Filter{Kind: kind, Value: value, Action: action}
	return f, f.compile()
}

// Config is the complete configuration.
type Config struct {
	Me        Me                  `toml:"me"`
	Pod       Pod                 `toml:"pod"`
	Publish   Publish             `toml:"publish"`
	Sync      Sync                `toml:"sync"`
	UI        UI                  `toml:"ui"`
	Spelling  Spelling            `toml:"spelling"`
	Images    Images              `toml:"images"`
	Notify    Notify              `toml:"notify"`
	Discovery Discovery           `toml:"discovery"`
	Archive   Archive             `toml:"archive"`
	Filters   []Filter            `toml:"filters"`
	Keys      map[string][]string `toml:"keys"`

	// Path is the user's config file: what they set, and where changes go.
	Path string `toml:"-"`
	// System is the server-wide file read before it, if any (see
	// system.go). SystemMe: the identity is the one it gives this account,
	// untouched by the user's file.
	System   *System `toml:"-"`
	SystemMe bool    `toml:"-"`
	// Account is the one it's for: see Use.
	Account Account `toml:"-"`
}

// Default returns the built-in defaults.
func Default() *Config {
	return &Config{
		Publish: Publish{Timeout: dur(60 * time.Second), DelayFor: dur(3 * time.Minute), StampClient: true},
		Sync: Sync{
			Interval:       dur(10 * time.Minute),
			Concurrency:    8,
			Timeout:        dur(20 * time.Second),
			RespectRefresh: true,
			MaxFeedBytes:   10 << 20,
		},
		UI: UI{
			Theme:        "twtxter",
			Mode:         "auto",
			Timeline:     "chronological",
			ThreadView:   "tree",
			RelativeTime: true,
			Mouse:        true,
			MarkRead:     "on-select",
			SoftLimit:    0,
			SidebarWidth: 26,
			ThreadRatio:  60,
			PreviewLines: 2,
			ShowDomain:   "always",
		},
		Spelling:  Spelling{Enabled: true, Languages: []string{"en_GB"}},
		Images:    Images{Protocol: "auto", Avatars: true, InlineMedia: true, MaxBytes: 8 << 20},
		Notify:    Notify{Toast: true, Terminal: "auto"},
		Discovery: Discovery{Peek: true, PeekInterval: dur(time.Hour), MaxPeekFeeds: 200, Local: true},
		Archive:   Archive{Enabled: true, MaxTwts: 1000, Keep: 100},
		Keys:      map[string][]string{},
	}
}

// Paths are the XDG locations twtxter uses.
type Paths struct {
	ConfigFile string
	ThemesDir  string
	DictDir    string // spelling dictionaries, and the user's own words
	DataDir    string
	CacheDir   string
}

// DefaultPaths resolves XDG base directories (also on macOS, as is customary
// for terminal programs).
func DefaultPaths() Paths {
	home, _ := os.UserHomeDir()
	xdg := func(env, fallback string) string {
		if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(home, fallback)
	}
	cfg := filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "twtxter")
	return Paths{
		ConfigFile: filepath.Join(cfg, "config.toml"),
		ThemesDir:  filepath.Join(cfg, "themes"),
		DictDir:    filepath.Join(cfg, "dictionaries"),
		DataDir:    filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), "twtxter"),
		CacheDir:   filepath.Join(xdg("XDG_CACHE_HOME", ".cache"), "twtxter"),
	}
}

// ErrNotExist is returned by Load when the config file is missing (first
// run), and there's no system file to go by either.
var ErrNotExist = errors.New("config file does not exist")

// Load reads the configuration: the built-in defaults, then the system file
// if there's one (see system.go), then the user's file at path. Problems
// that still allow running (unknown keys, invalid values, a system file
// that can't be used) are returned as warnings and the offending settings
// fall back to their defaults; only an unreadable or syntactically broken
// file at path is an error.
func Load(path string) (*Config, []string, error) {
	cfg := Default()
	cfg.Path = path
	warnings := cfg.loadSystem()
	sysMe := cfg.Me
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if cfg.System == nil {
			return cfg, warnings, ErrNotExist
		}
	case err != nil:
		return cfg, warnings, err
	default:
		w, err := decodeLayer(cfg, b, path)
		warnings = append(warnings, w...)
		if err != nil {
			return Default(), nil, err
		}
	}
	if cfg.System != nil {
		// An empty value in the user's [me] is one they didn't set.
		if cfg.Me.Nick == "" {
			cfg.Me.Nick = sysMe.Nick
		}
		if cfg.Me.URL == "" {
			cfg.Me.URL = sysMe.URL
		}
		if cfg.Me.FeedFile == "" {
			cfg.Me.FeedFile = sysMe.FeedFile
		}
	}
	warnings = append(warnings, cfg.validate()...)
	cfg.SystemMe = cfg.System.Complete() && cfg.Me == sysMe
	return cfg, warnings, nil
}

// loadSystem reads the system file into c, if there's one to use, and
// fills in [me] for the account twtxter runs as.
func (c *Config) loadSystem() []string {
	p, err := findSystem()
	if p == "" {
		return nil
	}
	var b []byte
	if err == nil {
		b, err = os.ReadFile(p)
	}
	if err != nil {
		return []string{fmt.Sprintf("ignoring %s: %v", p, err)}
	}
	warnings, err := decodeLayer(c, b, p)
	if err != nil {
		return append(warnings, fmt.Sprintf("ignoring %v", err))
	}
	sys := &System{Path: p, Me: c.Me}
	c.Me = Me{}
	if sys.Me.FeedFile != "" || sys.Me.URL != "" {
		if sys.Me.Nick == "" {
			sys.Me.Nick = "%user"
		}
		c.Me = sys.For(CurrentLogin())
	}
	c.System = sys
	return warnings
}

// decodeLayer decodes one file of the configuration on top of what cfg
// holds: only the settings in it change. Unknown settings are warnings; a
// file that doesn't parse is an error, and leaves cfg alone.
func decodeLayer(cfg *Config, b []byte, path string) ([]string, error) {
	var warnings []string
	probe := Default()
	err := toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(probe)
	var strict *toml.StrictMissingError
	var de *toml.DecodeError
	switch {
	case err == nil:
	case errors.As(err, &strict):
		for _, e := range strict.Errors {
			row, col := e.Position()
			warnings = append(warnings, fmt.Sprintf("%s:%d:%d: unknown setting %q ignored", path, row, col, strings.Join(e.Key(), ".")))
		}
	case errors.As(err, &de):
		row, col := de.Position()
		return nil, fmt.Errorf("%s:%d:%d: %s", path, row, col, de.Error())
	default:
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := toml.Unmarshal(b, cfg); err != nil {
		return warnings, fmt.Errorf("%s: %w", path, err)
	}
	return warnings, nil
}

func (c *Config) validate() []string {
	d := Default()
	var w []string
	bad := func(key, val string, def any) {
		w = append(w, fmt.Sprintf("%s: invalid %s %q, using %v", c.Path, key, val, def))
	}
	oneOf := func(v string, allowed ...string) bool {
		for _, a := range allowed {
			if v == a {
				return true
			}
		}
		return false
	}
	if !oneOf(c.UI.Mode, "auto", "dark", "light") {
		bad("ui.mode", c.UI.Mode, d.UI.Mode)
		c.UI.Mode = d.UI.Mode
	}
	if !oneOf(c.UI.Timeline, "chronological", "grouped") {
		bad("ui.timeline", c.UI.Timeline, d.UI.Timeline)
		c.UI.Timeline = d.UI.Timeline
	}
	if !oneOf(c.UI.ThreadView, "tree", "flat") {
		bad("ui.thread_view", c.UI.ThreadView, d.UI.ThreadView)
		c.UI.ThreadView = d.UI.ThreadView
	}
	if !oneOf(c.UI.MarkRead, "on-select", "explicit") {
		bad("ui.mark_read", c.UI.MarkRead, d.UI.MarkRead)
		c.UI.MarkRead = d.UI.MarkRead
	}
	if c.UI.SidebarWidth < 16 || c.UI.SidebarWidth > 60 {
		bad("ui.sidebar_width", fmt.Sprint(c.UI.SidebarWidth), d.UI.SidebarWidth)
		c.UI.SidebarWidth = d.UI.SidebarWidth
	}
	if c.UI.ThreadRatio < 30 || c.UI.ThreadRatio > 80 {
		bad("ui.thread_ratio", fmt.Sprint(c.UI.ThreadRatio), d.UI.ThreadRatio)
		c.UI.ThreadRatio = d.UI.ThreadRatio
	}
	if !oneOf(c.UI.ShowDomain, "always", "ambiguous", "never") {
		bad("ui.show_domain", c.UI.ShowDomain, d.UI.ShowDomain)
		c.UI.ShowDomain = d.UI.ShowDomain
	}
	if c.UI.PreviewLines < 1 || c.UI.PreviewLines > 3 {
		bad("ui.preview_lines", fmt.Sprint(c.UI.PreviewLines), d.UI.PreviewLines)
		c.UI.PreviewLines = d.UI.PreviewLines
	}
	if !oneOf(c.Images.Protocol, "auto", "kitty", "iterm2", "sixel", "halfblock", "identicon", "none") {
		bad("images.protocol", c.Images.Protocol, d.Images.Protocol)
		c.Images.Protocol = d.Images.Protocol
	}
	if !oneOf(c.Notify.Terminal, "auto", "osc9", "osc777", "osc99", "bell", "off") {
		bad("notify.terminal", c.Notify.Terminal, d.Notify.Terminal)
		c.Notify.Terminal = d.Notify.Terminal
	}
	if c.Sync.Interval.Duration < MinSyncInterval {
		bad("sync.interval", c.Sync.Interval.String(), "1m minimum")
		c.Sync.Interval = dur(MinSyncInterval)
	}
	if c.Sync.Concurrency < 1 || c.Sync.Concurrency > 64 {
		bad("sync.concurrency", fmt.Sprint(c.Sync.Concurrency), d.Sync.Concurrency)
		c.Sync.Concurrency = d.Sync.Concurrency
	}
	if c.Sync.Timeout.Duration <= 0 {
		c.Sync.Timeout = d.Sync.Timeout
	}
	if c.Sync.MaxFeedBytes <= 0 {
		c.Sync.MaxFeedBytes = d.Sync.MaxFeedBytes
	}
	w = append(w, c.validateFeed()...)
	if c.Discovery.PeekInterval.Duration < MinPeekInterval {
		c.Discovery.PeekInterval = dur(MinPeekInterval)
	}
	kept := c.Filters[:0]
	for _, f := range c.Filters {
		if f.Action == "" {
			f.Action = "hide"
		}
		switch {
		case !oneOf(f.Kind, "keyword", "regex", "feed") || f.Value == "":
			w = append(w, fmt.Sprintf("%s: ignoring filter %+v (kind must be keyword, regex or feed)", c.Path, f))
			continue
		case !oneOf(f.Action, "hide", "dim"):
			w = append(w, fmt.Sprintf("%s: filter action %q must be hide or dim", c.Path, f.Action))
			continue
		case f.Kind == "regex":
			if err := f.compile(); err != nil {
				w = append(w, fmt.Sprintf("%s: bad filter regex %q: %v", c.Path, f.Value, err))
				continue
			}
		}
		kept = append(kept, f)
	}
	c.Filters = kept
	if c.Keys == nil {
		c.Keys = map[string][]string{}
	}
	return w
}

// validateFeed is validate for a local feed's settings, those that can be
// in an account's file: [me], [publish] and [archive].
func (c *Config) validateFeed() []string {
	d := Default()
	var w []string
	bad := func(key, val string, def any) {
		w = append(w, fmt.Sprintf("%s: invalid %s %q, using %v", c.Path, key, val, def))
	}
	if c.Publish.Timeout.Duration <= 0 {
		c.Publish.Timeout = d.Publish.Timeout
	}
	if v := c.Publish.DelayFor.Duration; v < MinDelay || v > MaxDelay {
		bad("publish.delay_for", c.Publish.DelayFor.String(), FormatDuration(d.Publish.DelayFor.Duration)+" (it must be between 10s and 1h)")
		c.Publish.DelayFor = d.Publish.DelayFor
	}
	if c.Archive.MaxTwts < 10 {
		bad("archive.max_twts", fmt.Sprint(c.Archive.MaxTwts), d.Archive.MaxTwts)
		c.Archive.MaxTwts = d.Archive.MaxTwts
	}
	if c.Archive.Keep < 0 || c.Archive.Keep >= c.Archive.MaxTwts {
		c.Archive.Keep = min(d.Archive.Keep, c.Archive.MaxTwts/2)
	}
	c.Me.FeedFile = ExpandHome(c.Me.FeedFile)
	return w
}

// ExpandHome expands a leading "~/".
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// Configured reports whether there's an account to use: a local feed, with
// its identity section complete, or one on a pod.
func (c *Config) Configured() bool { return c.OnPod() || c.HasLocal() }

// HasLocal reports whether the identity section of a local feed is
// complete.
func (c *Config) HasLocal() bool {
	return c.Me.Nick != "" && c.Me.URL != "" && c.Me.FeedFile != ""
}

// OnPod reports whether twtxter is connected to an account on a pod.
func (c *Config) OnPod() bool { return c.Pod.URL != "" && c.Pod.Nick != "" }

// UsePod makes the configuration the pod account's, in memory: no feed
// file, publish command or archiving is left in it, so nothing can touch
// or publish the local feed while connected.
func (c *Config) UsePod(feedURL string) {
	c.Me = Me{Nick: c.Pod.Nick, URL: feedURL}
	c.Publish = Default().Publish
	c.Archive.Enabled = false
}
