package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// importedMsg is a list of feeds read to follow.
type importedMsg struct {
	src   string         // the file or URL, as entered
	found int            // feeds it lists
	fresh []twtxt.Follow // those you don't follow yet
	err   error
}

// importFollows asks for a file or URL listing feeds, offering the twtxt
// client's configuration when there is one, then asks before following
// those you don't follow yet, in one change.
func (a *App) importFollows() tea.Cmd {
	def := ""
	if c := core.FindOtherClient(); c != nil {
		def = shortPath(c.Config)
	}
	return a.prompt("Import follows from a file or URL", "~/.config/twtxt/config, a twtxt feed, or nick url lines", def, func(src string) tea.Cmd {
		if src = strings.TrimSpace(src); src == "" {
			return nil
		}
		svc := a.svc
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			list, err := svc.LoadFollowList(ctx, src)
			if err != nil {
				return importedMsg{src: src, err: err}
			}
			fresh, err := svc.NewFollows(list)
			return importedMsg{src, len(list), fresh, err}
		}
	})
}

// maxNames is how many nicks nickList names.
const maxNames = 8

// nickList names feeds and where they are: "alice (alice.example), bob
// (bob.example) and 3 more". A nick alone can be anything ("twtxt").
func nickList(fs []twtxt.Follow) string {
	var names []string
	for _, f := range fs[:min(len(fs), maxNames)] {
		name := f.Nick
		if host := store.HostNick(f.URL); host != "" && host != f.Nick {
			name += " (" + host + ")"
		}
		names = append(names, name)
	}
	list := strings.Join(names, ", ")
	if len(fs) > maxNames {
		list += fmt.Sprintf(" and %d more", len(fs)-maxNames)
	}
	return list
}

func (a *App) onImported(msg importedMsg) tea.Cmd {
	n := len(msg.fresh)
	switch {
	case msg.err != nil:
		return a.toast(toastErr, "Couldn't read "+msg.src+": "+msg.err.Error())
	case msg.found == 0:
		return a.toast(toastWarn, "No feeds found in "+msg.src+". twtxter reads the twtxt client's configuration, a feed's # follow lines, or a list of nick url lines.")
	case n == 0:
		return a.toast(toastInfo, fmt.Sprintf("You follow all %d %s in %s already", msg.found, plural(msg.found, "feed", "feeds"), msg.src))
	}
	text := fmt.Sprintf("%s lists %d %s you don't follow yet: %s.", msg.src, n, plural(n, "feed", "feeds"), nickList(msg.fresh))
	switch k := msg.found - n; {
	case k == 1:
		text += " You follow the other one already."
	case k > 1:
		text += fmt.Sprintf(" You follow the other %d already.", k)
	}
	if !a.onPod() {
		text += "\n\nThey go into your feed's follow list, published with it."
	}
	fresh := msg.fresh
	return a.confirm(fmt.Sprintf("Follow %d %s?", n, plural(n, "feed", "feeds")), text, "Follow", func() tea.Cmd {
		return a.runChange(func(ctx context.Context) (core.Change, error) { return a.svc.FollowMany(ctx, fresh) })
	})
}
