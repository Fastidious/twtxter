package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
)

// Publishing settings: edit the publish hook from the TUI, test it for real,
// and save it in place, into config.toml or the feed's own file, without
// restarting.

const publishOutputRows = 5

type publishTestMsg core.HookResult

type publishOverlay struct {
	fm      *form
	running bool
	result  *core.HookResult
}

func (a *App) openPublishSettings() tea.Cmd {
	fm := &form{st: a.st, title: "Publishing settings", width: min(84, a.width-4)}
	dir := shortPath(filepath.Dir(a.cfg.Me.FeedFile))
	fm.intro = "After every change to your feed, twtxter runs this command to upload it (with sh -c, in " + dir + "). Saved to " + shortPath(a.cfg.FeedPath()) + "; applies right away."
	if a.svc.ServedInPlace() {
		fm.intro = "On this server the web server publishes your feed file (" + shortPath(a.cfg.Me.FeedFile) + ") as it is, so you need no command. One you set here runs after every change too (with sh -c, in " + dir + "). Saved to " + shortPath(a.cfg.FeedPath()) + "; applies right away."
	} else if core.BroadFeedDir(filepath.Dir(a.cfg.Me.FeedFile)) {
		fm.intro = "⚠ Your feed is directly in " + dir + ", so upload just the file ($TWTXTER_FEED_FILE): twtxter refuses commands that use $TWTXTER_FEED_DIR, and runs commands in an empty folder. Saved to " + shortPath(a.cfg.FeedPath()) + "; applies right away."
	}
	fm.addInput("Publish command",
		"Available: $TWTXTER_FEED_FILE, $TWTXTER_FEED_DIR, $TWTXTER_CHANGED_FILES (one per line), $TWTXTER_ACTION, $TWTXTER_TWT_HASH. Leave empty to only save locally.",
		`rsync -az "$TWTXTER_FEED_FILE" me@host:/var/www/twtxt.txt`, a.cfg.Publish.Hook)
	fm.addInput("Timeout", "How long the command may run before it's stopped, e.g. 60s or 2m.", "60s", config.FormatDuration(a.cfg.Publish.Timeout.Duration))
	delay := delayOff
	if a.cfg.Publish.Delay {
		delay = delayOn
	}
	fm.addChoice("Delay new twts and replies",
		"←→ switch. On: new twts and replies are saved right away but published only after the delay below, so you can still edit or delete them before anyone sees them. Anything else you change meanwhile waits with them. Quitting publishes at once.",
		[]string{delayOff, delayOn}, delay)
	fm.addInput("Delay for", "How long to wait before publishing, from 10s to 1h, e.g. 3m. Each new twt or reply, and each edit of one that's waiting, starts the wait again.", "3m", config.FormatDuration(a.cfg.Publish.DelayFor.Duration))
	archive := archiveOff
	if a.cfg.Archive.Enabled {
		archive = archiveOn
	}
	fm.addChoice("Archive old twts", "Only for a local feed; upload archive files alongside it. On: when the feed grows past the limit below, move its oldest twts into archive files. Off: the feed stays whole, and an archive still waiting to be online is dropped.", []string{archiveOff, archiveOn}, archive)
	fm.addInput("Archive after", "Start an archive when the feed has more than this many twts (at least 10).", "1000", strconv.Itoa(a.cfg.Archive.MaxTwts))
	fm.addInput("Keep in feed", "Leave this many newest twts in the feed after archiving (less than the limit above).", "100", strconv.Itoa(a.cfg.Archive.Keep))
	fm.footer = "⇥ move · ctrl+t test now · ctrl+s save · esc cancel"
	o := &publishOverlay{fm: fm}
	fm.extraRows = publishOutputRows
	fm.extra = func() []string { return o.output(a) }
	fm.submit = func(v []string) (tea.Cmd, string) {
		if msg := quotedHook(v[0]); msg != "" {
			return nil, msg
		}
		timeout, msg := parseHookTimeout(v[1])
		if msg != "" {
			return nil, msg
		}
		delayFor, msg := parseDelay(v[3])
		if msg != "" {
			return nil, msg
		}
		maxTwts, keep, msg := parseArchiveLimits(v[5], v[6])
		if msg != "" {
			return nil, msg
		}
		if a.cfg.FeedPath() == "" {
			return nil, "No config file to save to"
		}
		p := config.Publish{
			Hook:     v[0],
			Timeout:  config.Duration{Duration: timeout},
			Delay:    v[2] == delayOn,
			DelayFor: config.Duration{Duration: delayFor},
			// Set in the feed's metadata form.
			StampClient: a.cfg.Publish.StampClient,
		}
		if err := config.SetPublish(a.cfg.FeedPath(), p); err != nil {
			return nil, err.Error()
		}
		archive := config.Archive{Enabled: v[4] == archiveOn, MaxTwts: maxTwts, Keep: keep}
		if err := config.SetArchive(a.cfg.FeedPath(), archive); err != nil {
			return nil, err.Error()
		}
		a.cfg.Publish = p
		a.cfg.Archive = archive
		a.svc.PendingArchive() // drops the one waiting if archiving is now off
		a.hookWarned, a.archiveWarned = false, false
		if v[0] == "" {
			return a.toast(toastInfo, "Saved: changes will only be kept locally"), ""
		}
		return a.toast(toastOK, "Publishing settings saved"), ""
	}
	fm.start()
	a.overlays = append(a.overlays, o)
	return nil
}

// The choices of "Delay new twts and replies" and "Archive old twts".
const (
	delayOff = "Off"
	delayOn  = "On"

	archiveOff = "Off"
	archiveOn  = "On"
)

// quotedHook says what's wrong with a publish command that's all in quotes,
// as when it's copied from config.toml with those around it: the shell takes
// it for the name of one program. "" when it isn't, or when it may be such a
// name, as of a script in a folder with a space in its name.
func quotedHook(hook string) string {
	hook = strings.TrimSpace(hook)
	if len(hook) < 2 {
		return ""
	}
	q, in := hook[:1], hook[1:len(hook)-1]
	switch {
	case !strings.HasSuffix(hook, q):
		return ""
	case q == "'" && !strings.Contains(in, q):
	case q == `"` && !strings.Contains(strings.NewReplacer(`\\`, "", `\"`, "").Replace(in), q):
	default:
		return ""
	}
	words := strings.Fields(in)
	if len(words) < 2 {
		return ""
	}
	program := func(s string) bool {
		_, err := exec.LookPath(config.ExpandHome(os.ExpandEnv(s)))
		return err == nil
	}
	if program(in) || strings.Contains(words[0], "/") && !program(words[0]) {
		return ""
	}
	return "Remove the " + q + " around the command: the shell takes it for one name"
}

// parseArchiveLimits reads the archive limits; an empty one is the default
// (for keep, one that fits a small limit, as when the config is loaded).
func parseArchiveLimits(maxTwts, keep string) (int, int, string) {
	d := config.Default().Archive
	limit, retain := d.MaxTwts, d.Keep
	var err error
	if s := strings.TrimSpace(maxTwts); s != "" {
		if limit, err = strconv.Atoi(s); err != nil || limit < 10 {
			return 0, 0, "Archive after must be a whole number of at least 10"
		}
	}
	if s := strings.TrimSpace(keep); s == "" {
		retain = min(retain, limit/2)
	} else if retain, err = strconv.Atoi(s); err != nil || retain < 0 || retain >= limit {
		return 0, 0, "Keep in feed must be a whole number from 0 to less than Archive after"
	}
	return limit, retain, ""
}

func parseDelay(s string) (time.Duration, string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return config.Default().Publish.DelayFor.Duration, ""
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < config.MinDelay || d > config.MaxDelay {
		return 0, "Delay must be a duration between 10s and 1h, like 90s or 3m"
	}
	return d, ""
}

func parseHookTimeout(s string) (time.Duration, string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 60 * time.Second, ""
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Second || d > 30*time.Minute {
		return 0, "Timeout must be a duration between 1s and 30m, like 60s or 2m"
	}
	return d, ""
}

func (o *publishOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "ctrl+t" {
		return false, o.test(a)
	}
	return o.fm.update(msg)
}

func (o *publishOverlay) View(a *App) string { return o.fm.view(a.height) }

func (o *publishOverlay) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/4, 0)
}

// test runs the command as typed (saved or not), for real.
func (o *publishOverlay) test(a *App) tea.Cmd {
	if o.running {
		return nil
	}
	hook := strings.TrimSpace(o.fm.fields[0].value())
	timeout, msg := parseHookTimeout(o.fm.fields[1].value())
	if msg == "" {
		msg = quotedHook(hook)
	}
	if msg != "" {
		o.fm.err = msg
		return nil
	}
	o.fm.err = ""
	if hook == "" {
		o.result = &core.HookResult{Skipped: true}
		return nil
	}
	o.running, o.result = true, nil
	a.hooksRunning++
	svc := a.svc
	ch := core.Change{Action: "test", Summary: "test", Files: []string{a.cfg.Me.FeedFile}}
	return tea.Batch(a.spin(), func() tea.Msg {
		return publishTestMsg(svc.RunHookWith(context.Background(), hook, timeout, ch))
	})
}

// output is the test area under the form.
func (o *publishOverlay) output(a *App) []string {
	st := a.st
	w := o.fm.width - 6
	line := func(s string) string { return ansi.Truncate(s, w, "…") }
	switch {
	case o.running:
		return []string{st.accent.Render(a.spinner()) + st.muted.Render(" running the command…")}
	case o.result == nil:
		if _, held := a.svc.Holding(); held {
			return []string{st.warn.Render(line("ctrl+t runs the command now, for real: your twt that's waiting is published with it."))}
		}
		return []string{st.faint.Render(line("ctrl+t runs the command now (for real, TWTXTER_ACTION=test) and shows its output here."))}
	case o.result.Skipped && a.svc.ServedInPlace():
		return []string{st.muted.Render(line("No command needed: the web server publishes your feed file as it is."))}
	case o.result.Skipped:
		return []string{st.muted.Render("No command: changes are only saved locally.")}
	}
	r := o.result
	var lines []string
	if r.Err != nil {
		lines = append(lines, st.err.Render(line("✗ "+r.Err.Error())))
	} else {
		took := r.Duration.Round(100 * time.Millisecond)
		if r.Duration < time.Second {
			took = r.Duration.Round(time.Millisecond)
		}
		lines = append(lines, st.success.Render(fmt.Sprintf("✓ worked in %s", took)))
	}
	out := strings.Split(strings.TrimSpace(r.Output), "\n")
	if len(out) == 1 && out[0] == "" {
		out = []string{"(no output)"}
	}
	if len(out) > publishOutputRows-1 {
		out = out[len(out)-(publishOutputRows-1):]
	}
	for _, l := range out {
		lines = append(lines, "  "+st.faint.Render(line(l)))
	}
	return lines
}
