package ui

import (
	"fmt"
	"sort"
	"strings"
)

// Action identifies a user command. Every action can be rebound in the
// [keys] section of the config.
type Action string

const (
	ActUp          Action = "up"
	ActDown        Action = "down"
	ActPageUp      Action = "page_up"
	ActPageDown    Action = "page_down"
	ActTop         Action = "top"
	ActBottom      Action = "bottom"
	ActNextPane    Action = "next_pane"
	ActPrevPane    Action = "prev_pane"
	ActOpen        Action = "open"
	ActBack        Action = "back"
	ActNew         Action = "new"
	ActReply       Action = "reply"
	ActBranch      Action = "branch_reply"
	ActEdit        Action = "edit"
	ActDelete      Action = "delete"
	ActOpenLink    Action = "open_link"
	ActImages      Action = "view_image"
	ActCopy        Action = "copy"
	ActBookmark    Action = "bookmark"
	ActMute        Action = "mute"
	ActFollow      Action = "follow"
	ActRename      Action = "rename_feed"
	ActProfile     Action = "profile"
	ActToggleRead  Action = "toggle_read"
	ActNextUnread  Action = "next_unread"
	ActAllRead     Action = "mark_all_read"
	ActAllReadAll  Action = "mark_everything_read"
	ActGrouped     Action = "toggle_grouped"
	ActSaveGrouped Action = "save_timeline_default"
	ActThreadMode  Action = "toggle_thread_view"
	ActSaveThread  Action = "save_thread_view_default"
	ActMaximize    Action = "maximize"
	ActRaw         Action = "toggle_raw"
	ActSearch      Action = "search"
	ActPalette     Action = "palette"
	ActHelp        Action = "help"
	ActRefresh     Action = "refresh"
	ActQuit        Action = "quit"
	ActSidebar     Action = "toggle_sidebar"
	ActView1       Action = "view_timeline"
	ActView2       Action = "view_mentions"
	ActView3       Action = "view_threads"
	ActView4       Action = "view_bookmarks"
	ActView5       Action = "view_discover"
	ActView6       Action = "view_feeds"
	ActView7       Action = "view_me"
	ActView8       Action = "view_pod"
	ActFollowURL   Action = "follow_url"
	ActMetadata    Action = "edit_metadata"
	ActRetryHook   Action = "retry_publish"
	ActCycleTheme  Action = "cycle_theme"
	ActToggleBots  Action = "toggle_bots"
	ActLoadArchive Action = "load_archive"
	ActPublishCfg  Action = "publishing_settings"
	ActSyncCfg     Action = "sync_settings"
	ActBackground  Action = "background"
	ActImport      Action = "import_follows"
	ActConnect     Action = "connect_pod"
	ActDisconnect  Action = "disconnect_pod"
	ActAccounts    Action = "accounts"
	ActAddAccount  Action = "add_pod_account"
	ActAddFeed     Action = "add_local_feed"
)

type binding struct {
	action Action
	keys   []string
	help   string
	group  string
}

// defaultBindings is the arrows + mnemonics keymap. Order defines help order.
var defaultBindings = []binding{
	{ActUp, []string{"up"}, "previous item", "Move"},
	{ActDown, []string{"down"}, "next item", "Move"},
	{ActPageUp, []string{"pgup"}, "page up", "Move"},
	{ActPageDown, []string{"pgdown"}, "page down", "Move"},
	{ActTop, []string{"home"}, "first item", "Move"},
	{ActBottom, []string{"end"}, "last item", "Move"},
	{ActNextPane, []string{"tab", "right"}, "next pane", "Move"},
	{ActPrevPane, []string{"shift+tab", "left"}, "previous pane", "Move"},
	{ActOpen, []string{"enter"}, "open / zoom into branch", "Move"},
	{ActBack, []string{"esc", "backspace"}, "back / zoom out / close", "Move"},
	{ActNextUnread, []string{"space"}, "jump to next unread", "Move"},

	{ActNew, []string{"n"}, "new twt", "Twt"},
	{ActReply, []string{"r"}, "reply", "Twt"},
	{ActBranch, []string{"R"}, "branch off a new sub-thread", "Twt"},
	{ActEdit, []string{"e"}, "edit your twt", "Twt"},
	{ActDelete, []string{"d"}, "delete your twt", "Twt"},
	{ActOpenLink, []string{"o"}, "open a link", "Twt"},
	{ActImages, []string{"i"}, "view image / avatar", "Twt"},
	{ActCopy, []string{"y"}, "copy text, hash or URL", "Twt"},
	{ActBookmark, []string{"b"}, "bookmark", "Twt"},
	{ActMute, []string{"m"}, "mute feed or thread", "Twt"},
	{ActFollow, []string{"f"}, "follow / unfollow author", "Twt"},
	{ActRename, []string{"N"}, "rename a feed you follow", "Twt"},
	{ActProfile, []string{"p"}, "author's profile", "Twt"},
	{ActToggleRead, []string{"u"}, "toggle read", "Twt"},
	{ActRaw, []string{"x"}, "show raw twt text", "Twt"},

	{ActAllRead, []string{"A"}, "mark this view as read", "View"},
	{ActAllReadAll, nil, "mark everything as read", "View"},
	{ActGrouped, []string{"g"}, "group timeline by conversation", "View"},
	{ActSaveGrouped, nil, "make the current grouping the default", "View"},
	{ActThreadMode, []string{"t"}, "thread: tree / flat", "View"},
	{ActSaveThread, nil, "make the current thread view the default", "View"},
	{ActMaximize, []string{"z"}, "maximize pane", "View"},
	{ActSidebar, []string{"ctrl+b"}, "toggle sidebar", "View"},
	{ActSearch, []string{"/"}, "search", "View"},
	{ActView1, []string{"1"}, "timeline", "View"},
	{ActView2, []string{"2"}, "mentions", "View"},
	{ActView3, []string{"3"}, "your threads", "View"},
	{ActView4, []string{"4"}, "bookmarks", "View"},
	{ActView5, []string{"5"}, "discover", "View"},
	{ActView6, []string{"6"}, "feeds", "View"},
	{ActView7, []string{"7"}, "your feed", "View"},
	{ActView8, []string{"8"}, "everyone on your pod, or on this server", "View"},

	{ActPalette, []string{"ctrl+p", ":"}, "command palette", "App"},
	{ActRefresh, []string{"ctrl+r", "f5"}, "refresh feeds", "App"},
	{ActFollowURL, []string{"F"}, "follow a feed URL", "App"},
	{ActImport, nil, "import follows from another client or a list", "App"},
	{ActMetadata, []string{"M"}, "edit your feed's metadata", "App"},
	{ActRetryHook, []string{"P"}, "publish now / retry publishing", "App"},
	{ActCycleTheme, []string{"T"}, "next theme", "App"},
	{ActToggleBots, []string{"B"}, "hide/show bots & bridges", "App"},
	{ActLoadArchive, []string{"L"}, "load archived twts of feed", "App"},
	{ActPublishCfg, nil, "publishing settings", "App"},
	{ActSyncCfg, nil, "sync settings: how often feeds are fetched", "App"},
	{ActAccounts, []string{"a"}, "accounts: switch, add or remove", "App"},
	{ActAddAccount, nil, "add an account on a pod", "App"},
	{ActAddFeed, nil, "set up a local feed", "App"},
	{ActConnect, nil, "connect to an account on a pod", "App"},
	{ActDisconnect, nil, "disconnect from the pod", "App"},
	{ActBackground, []string{"ctrl+z"}, "hide, keep syncing in the background", "App"},
	{ActHelp, []string{"?"}, "help", "App"},
	{ActQuit, []string{"q", "ctrl+c"}, "quit", "App"},
}

// Keymap resolves keys to actions.
type Keymap struct {
	byKey    map[string]Action
	bindings []binding
}

// NewKeymap builds the keymap, applying overrides from the config. Unknown
// actions are reported as warnings.
func NewKeymap(overrides map[string][]string) (*Keymap, []string) {
	km := &Keymap{byKey: map[string]Action{}}
	var warnings []string
	known := map[Action]bool{}
	for _, b := range defaultBindings {
		known[b.action] = true
	}
	for name := range overrides {
		if !known[Action(name)] {
			warnings = append(warnings, fmt.Sprintf("keys: unknown action %q", name))
		}
	}
	// Keys claimed by overrides are removed from other actions.
	claimed := map[string]bool{}
	for _, ks := range overrides {
		for _, k := range ks {
			claimed[normKey(k)] = true
		}
	}
	for _, b := range defaultBindings {
		nb := b
		if ks, ok := overrides[string(b.action)]; ok {
			nb.keys = nil
			for _, k := range ks {
				nb.keys = append(nb.keys, normKey(k))
			}
		} else {
			var keep []string
			for _, k := range b.keys {
				if !claimed[k] {
					keep = append(keep, k)
				}
			}
			nb.keys = keep
		}
		for _, k := range nb.keys {
			km.byKey[k] = nb.action
		}
		km.bindings = append(km.bindings, nb)
	}
	return km, warnings
}

func normKey(k string) string {
	k = strings.TrimSpace(k)
	if k == " " {
		return "space"
	}
	return k
}

// Lookup returns the action bound to a key string (tea.KeyPressMsg.String()).
func (km *Keymap) Lookup(key string) (Action, bool) {
	if key == " " {
		key = "space"
	}
	a, ok := km.byKey[key]
	return a, ok
}

// Keys returns the keys of an action, formatted for display.
func (km *Keymap) Keys(a Action) string {
	for _, b := range km.bindings {
		if b.action == a {
			var out []string
			for _, k := range b.keys {
				out = append(out, prettyKey(k))
			}
			return strings.Join(out, "/")
		}
	}
	return ""
}

// First returns the first key of an action, formatted for display.
func (km *Keymap) First(a Action) string {
	for _, b := range km.bindings {
		if b.action == a && len(b.keys) > 0 {
			return prettyKey(b.keys[0])
		}
	}
	return ""
}

// Help returns the bindings grouped for the help screen, without those of
// actions that don't apply.
func (km *Keymap) Help(applies func(Action) bool) (groups []string, by map[string][]binding) {
	by = map[string][]binding{}
	for _, b := range km.bindings {
		if len(b.keys) == 0 || !applies(b.action) {
			continue
		}
		if _, ok := by[b.group]; !ok {
			groups = append(groups, b.group)
		}
		by[b.group] = append(by[b.group], b)
	}
	return groups, by
}

// Describe returns the help text of an action.
func (km *Keymap) Describe(a Action) string {
	for _, b := range km.bindings {
		if b.action == a {
			return b.help
		}
	}
	return string(a)
}

// Actions lists all actions sorted by help text (for the palette).
func (km *Keymap) Actions() []binding {
	out := append([]binding(nil), km.bindings...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].group < out[j].group })
	return out
}

func prettyKey(k string) string {
	switch k {
	case "up":
		return "↑"
	case "down":
		return "↓"
	case "left":
		return "←"
	case "right":
		return "→"
	case "enter":
		return "⏎"
	case "space":
		return "␣"
	case "pgup":
		return "PgUp"
	case "pgdown":
		return "PgDn"
	case "home":
		return "Home"
	case "end":
		return "End"
	case "backspace":
		return "⌫"
	case "tab":
		return "⇥"
	case "shift+tab":
		return "⇧⇥"
	}
	return k
}
