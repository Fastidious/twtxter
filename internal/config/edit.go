package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/pelletier/go-toml/v2"
)

// SetPublish updates the [publish] settings in the config file at path.
// The file is edited line by line, so comments, ordering and every other
// setting stay exactly as they were. The result is verified by parsing it
// before it replaces the original (atomically).
func SetPublish(path string, p Publish) error {
	return edit(path, func(lines []string) []string {
		lines = setKey(lines, "publish", "hook", tomlString(p.Hook))
		lines = setKey(lines, "publish", "timeout", tomlString(FormatDuration(p.Timeout.Duration)))
		lines = setKey(lines, "publish", "delay", strconv.FormatBool(p.Delay))
		return setKey(lines, "publish", "delay_for", tomlString(FormatDuration(p.DelayFor.Duration)))
	}, func(c *Config) bool {
		return c.Publish.Hook == p.Hook && c.Publish.Timeout == p.Timeout &&
			c.Publish.Delay == p.Delay && c.Publish.DelayFor == p.DelayFor
	})
}

// SetArchive updates the [archive] settings in the config file at path.
func SetArchive(path string, a Archive) error {
	return edit(path, func(lines []string) []string {
		lines = setKey(lines, "archive", "enabled", strconv.FormatBool(a.Enabled))
		lines = setKey(lines, "archive", "max_twts", strconv.Itoa(a.MaxTwts))
		return setKey(lines, "archive", "keep", strconv.Itoa(a.Keep))
	}, func(c *Config) bool { return c.Archive == a })
}

// SetSync updates how often feeds are fetched, in place: [sync] interval
// and respect_refresh, and [discovery] peek_interval.
func SetSync(path string, interval time.Duration, respectRefresh bool, peekInterval time.Duration) error {
	return edit(path, func(lines []string) []string {
		lines = setKey(lines, "sync", "interval", tomlString(FormatDuration(interval)))
		lines = setKey(lines, "sync", "respect_refresh", strconv.FormatBool(respectRefresh))
		return setKey(lines, "discovery", "peek_interval", tomlString(FormatDuration(peekInterval)))
	}, func(c *Config) bool {
		return c.Sync.Interval.Duration == interval && c.Sync.RespectRefresh == respectRefresh &&
			c.Discovery.PeekInterval.Duration == peekInterval
	})
}

// SetStampClient updates [publish] stamp_client in place.
func SetStampClient(path string, on bool) error {
	return edit(path, func(lines []string) []string {
		return setKey(lines, "publish", "stamp_client", strconv.FormatBool(on))
	}, func(c *Config) bool { return c.Publish.StampClient == on })
}

// SetMeURL updates [me] url in place.
func SetMeURL(path, url string) error {
	return edit(path, func(lines []string) []string {
		return setKey(lines, "me", "url", tomlString(url))
	}, func(c *Config) bool { return c.Me.URL == url })
}

// SetMe fills in the local feed's identity and publish command.
func SetMe(path string, me Me, hook string) error {
	return edit(path, func(lines []string) []string {
		lines = setKey(lines, "me", "nick", tomlString(me.Nick))
		lines = setKey(lines, "me", "url", tomlString(me.URL))
		lines = setKey(lines, "me", "feed_file", tomlString(me.FeedFile))
		return setKey(lines, "publish", "hook", tomlString(hook))
	}, func(c *Config) bool { return c.Me == me && c.Publish.Hook == hook })
}

// ClearMe takes the local feed out: its [me], and its publish command, so
// no other feed ends up with that.
func ClearMe(path string) error {
	return edit(path, func(lines []string) []string {
		lines = removeTable(dropComments(lines, "me"), "me")
		if !slices.ContainsFunc(lines, hookRe.MatchString) {
			return lines
		}
		// Emptied first, since it can take several lines, then taken out: an
		// empty one would hide the system file's.
		lines = setKey(lines, "publish", "hook", tomlString(""))
		return slices.DeleteFunc(lines, noHookRe.MatchString)
	}, func(c *Config) bool { return c.Me == Me{} && c.Publish.Hook == "" })
}

var (
	hookRe   = regexp.MustCompile(`^\s*hook\s*=`)
	noHookRe = regexp.MustCompile(`^\s*hook\s*=\s*''`)
)

// SetPod connects the config to an account on a pod: it adds the [pod]
// table, or changes it, and leaves the local feed's settings alone. The
// file is created if it doesn't exist yet.
func SetPod(path string, p Pod) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := WriteNew(path, Me{}, ""); err != nil {
			return err
		}
	}
	return edit(path, func(lines []string) []string {
		lines = setKey(lines, "pod", "nick", tomlString(p.Nick))
		return setKey(lines, "pod", "url", tomlString(p.URL))
	}, func(c *Config) bool { return c.Pod == p })
}

// ClearPod takes the [pod] table out again, leaving the rest of the file
// as it was.
func ClearPod(path string) error {
	return edit(path, func(lines []string) []string {
		return removeTable(lines, "pod")
	}, func(c *Config) bool { return c.Pod == Pod{} })
}

// SetTimeline updates [ui] timeline ("chronological" or "grouped") in place.
func SetTimeline(path, mode string) error {
	return edit(path, func(lines []string) []string {
		return setKey(lines, "ui", "timeline", strconv.Quote(mode))
	}, func(c *Config) bool { return c.UI.Timeline == mode })
}

// SetThreadView updates [ui] thread_view ("tree" or "flat") in place.
func SetThreadView(path, mode string) error {
	return edit(path, func(lines []string) []string {
		return setKey(lines, "ui", "thread_view", strconv.Quote(mode))
	}, func(c *Config) bool { return c.UI.ThreadView == mode })
}

// SetTheme updates [ui] theme in place.
func SetTheme(path, name string) error {
	return edit(path, func(lines []string) []string {
		return setKey(lines, "ui", "theme", strconv.Quote(name))
	}, func(c *Config) bool { return c.UI.Theme == name })
}

// SetHideBots updates [ui] hide_bots in place.
func SetHideBots(path string, hide bool) error {
	return edit(path, func(lines []string) []string {
		return setKey(lines, "ui", "hide_bots", strconv.FormatBool(hide))
	}, func(c *Config) bool { return c.UI.HideBots == hide })
}

// edit applies change to the file's lines, verifies the result parses and
// passes ok, then replaces the file atomically.
//
// With a system file in use (see system.go) a missing file is created, and
// holds only what changed: anything else comes from the system file.
func edit(path string, change func([]string) []string, ok func(*Config) bool) error {
	var lines []string
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist) && SystemFile() != "":
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		lines = userFileHeader(SystemFile())
	case err != nil:
		return err
	default:
		lines = strings.Split(string(b), "\n")
	}
	out := strings.Join(change(lines), "\n")
	check := Default()
	if err := toml.Unmarshal([]byte(out), check); err != nil {
		return fmt.Errorf("updating %s would break it: %w", path, err)
	}
	if !ok(check) {
		return errors.New("updating the config file failed verification")
	}
	return writeAtomic(path, []byte(out))
}

// FormatDuration writes durations the way people do in the config: "60s",
// "2m", "90m", "1h" rather than Go's "1m0s".
func FormatDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0 && d >= time.Hour:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0 && d >= 2*time.Minute:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0 && d < 2*time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return d.String()
}

var tableRe = regexp.MustCompile(`^\s*\[`)

// removeTable drops [table] and its settings, with the blank line setKey
// put before it. Comments inside stay.
func removeTable(lines []string, table string) []string {
	header := regexp.MustCompile(`^\s*\[\s*` + regexp.QuoteMeta(table) + `\s*\]\s*(#.*)?$`)
	assign := regexp.MustCompile(`^\s*[A-Za-z0-9_"'-]+\s*=`)
	var out []string
	in := false
	for _, l := range lines {
		switch {
		case header.MatchString(l):
			in = true
			if n := len(out); n > 0 && strings.TrimSpace(out[n-1]) == "" {
				out = out[:n-1]
			}
			continue
		case tableRe.MatchString(l):
			in = false
		case in && assign.MatchString(l):
			continue
		}
		out = append(out, l)
	}
	return out
}

// dropComments drops the comment lines in [table] that are above one of its
// settings. Those after the last one may be about the next table.
func dropComments(lines []string, table string) []string {
	header := regexp.MustCompile(`^\s*\[\s*` + regexp.QuoteMeta(table) + `\s*\]\s*(#.*)?$`)
	var out, held []string
	in := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case tableRe.MatchString(l):
			in = header.MatchString(l)
		case in && strings.HasPrefix(t, "#"):
			held = append(held, l)
			continue
		case in && t != "":
			held = nil // the setting they're about
		}
		out = append(append(out, held...), l)
		held = nil
	}
	return append(out, held...)
}

// setKey sets key = value inside [table], replacing an existing assignment
// (including multi-line string values) and keeping its trailing comment, or
// adding it after the table header; the table is appended when missing.
func setKey(lines []string, table, key, value string) []string {
	header := regexp.MustCompile(`^\s*\[\s*` + regexp.QuoteMeta(table) + `\s*\]\s*(#.*)?$`)
	keyRe := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(key) + `\s*=(.*)$`)
	assign := key + " = " + value

	start := -1
	for i, l := range lines {
		if header.MatchString(l) {
			start = i
			break
		}
	}
	if start < 0 {
		// Append the table, keeping a single trailing newline.
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		return append(lines, "", "["+table+"]", assign, "")
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if tableRe.MatchString(lines[i]) {
			end = i
			break
		}
	}
	for i := start + 1; i < end; i++ {
		m := keyRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		last := i
		v := strings.TrimSpace(m[1])
		for _, delim := range []string{`"""`, `'''`} {
			if strings.HasPrefix(v, delim) && strings.Count(v, delim) == 1 {
				// A multi-line string: drop lines up to its closing delimiter.
				for j := i + 1; j < end; j++ {
					if strings.Contains(lines[j], delim) {
						last = j
						break
					}
				}
			}
		}
		line := assign
		if last == i {
			line += trailingComment(m[1])
		}
		out := append([]string{}, lines[:i]...)
		out = append(out, line)
		return append(out, lines[last+1:]...)
	}
	out := append([]string{}, lines[:start+1]...)
	out = append(out, assign)
	return append(out, lines[start+1:]...)
}

// trailingComment returns the comment after a single-line value, with the
// spacing before it (` # chronological | grouped`), or "". A '#' only starts
// the comment once the text before it is a complete value, so a '#' inside
// a string doesn't count.
func trailingComment(v string) string {
	for i := 0; i < len(v); i++ {
		if v[i] != '#' {
			continue
		}
		var m map[string]any
		if toml.Unmarshal([]byte("k = "+v[:i]), &m) != nil {
			continue
		}
		j := i
		for j > 0 && (v[j-1] == ' ' || v[j-1] == '\t') {
			j--
		}
		return v[j:]
	}
	return ""
}

// tomlString renders s as a TOML string: a literal string when possible
// (no escaping, which suits shell commands full of $ and quotes), otherwise
// a basic string with escapes.
func tomlString(s string) string {
	literal := !strings.ContainsAny(s, "'\n\r")
	for _, r := range s {
		if unicode.IsControl(r) && r != '\t' {
			literal = false
		}
	}
	if literal {
		return "'" + s + "'"
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if unicode.IsControl(r) {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func writeAtomic(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config.toml.tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
