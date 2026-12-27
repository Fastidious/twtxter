package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func names(list []Account) string {
	var out []string
	for _, a := range list {
		out = append(out, a.Name())
	}
	return strings.Join(out, " ")
}

func listAt(t *testing.T, path string) ([]Account, []string) {
	t.Helper()
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Accounts()
}

var localMe = Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/me/twtxt.txt"}

func TestAccounts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := WriteNew(p, localMe, "true"); err != nil {
		t.Fatal(err)
	}
	if list, w := listAt(t, p); names(list) != "local" || len(w) > 0 {
		t.Fatalf("a local feed: %s %v", names(list), w)
	}
	ada := Pod{URL: "https://pod.example", Nick: "ada"}
	for _, a := range []Pod{ada, {URL: "https://pod.example", Nick: "Zed"}, {URL: "https://other.example:8443", Nick: "ada"}, ada, {URL: "https://pod.example", Nick: "ADA"}} {
		if err := AddPod(p, a); err != nil {
			t.Fatal(err)
		}
	}
	main, _ := os.ReadFile(p)
	list, w := listAt(t, p)
	if got := names(list); got != "ada@pod.example ada@other.example:8443 Zed@pod.example local" || len(w) > 0 {
		t.Errorf("accounts: %s %v", got, w)
	}
	if list[0].File != "" || list[1].File == "" || list[2].File == "" || list[3].Me != localMe {
		t.Errorf("where they come from: %+v", list)
	}

	// Looking one up.
	for name, want := range map[string]string{"local": "local", "zed": "Zed@pod.example", "ada@POD.example": "ada@pod.example"} {
		if a, err := FindAccount(list, name); err != nil || a.Name() != want {
			t.Errorf("%s: %s %v", name, a.Name(), err)
		}
	}
	if _, err := FindAccount(list, "ada"); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("two have that nick: %v", err)
	}
	if _, err := FindAccount(list, "eve"); err == nil || !strings.Contains(err.Error(), "Zed@pod.example") {
		t.Errorf("nobody has that nick: %v", err)
	}

	// Removing those with files leaves config.toml alone.
	for _, a := range list[1:3] {
		if err := RemovePod(p, a.Pod); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != string(main) {
		t.Error("config.toml changed")
	}
	if err := RemovePod(p, ada); err != nil {
		t.Fatal(err)
	}
	if list, _ := listAt(t, p); names(list) != "local" {
		t.Errorf("after removing them: %s", names(list))
	}
}

// A file that can't be used says why, and doesn't take the others along.
func TestAccountFilesWithProblems(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := SetPod(p, Pod{URL: "pod.example", Nick: "ada"}); err != nil { // by hand: no https://
		t.Fatal(err)
	}
	dir := AccountsDir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"broken.toml":  "[pod\n",
		"empty.toml":   "",
		"feed.toml":    "[pod]\nurl = 'gopher://x.example'\nnick = 'x'\n",
		"more.toml":    "[pod]\nurl = 'https://more.example'\nnick = 'mo'\n[ui]\ntheme = 'ansi'\n",
		"same.toml":    "[pod]\nurl = 'https://pod.example/'\nnick = 'ada'\n",
		"notes.txt":    "not an account",
		".hidden.toml": "[pod\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list, w := listAt(t, p)
	if got := names(list); got != "ada@pod.example mo@more.example" {
		t.Errorf("accounts: %s", got)
	}
	all := strings.Join(w, "\n")
	for _, want := range []string{"broken.toml", "empty.toml: it needs", "feed.toml: [pod] url", `more.toml: "ui`} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning about %s:\n%s", want, all)
		}
	}
	if len(w) != 4 {
		t.Errorf("%d warnings:\n%s", len(w), all)
	}
	// Removing an account takes every mention of it out.
	if err := RemovePod(p, list[0].Pod); err != nil {
		t.Fatal(err)
	}
	if list, _ := listAt(t, p); names(list) != "mo@more.example" {
		t.Errorf("after removing ada: %s", names(list))
	}
}

func TestRecentAccounts(t *testing.T) {
	dir := t.TempDir()
	data, one, other := filepath.Join(dir, "data"), filepath.Join(dir, "config.toml"), filepath.Join(dir, "alt.toml")
	if got := Recent(data, one); got != nil {
		t.Errorf("at first: %v", got)
	}
	for _, n := range []string{"local", "ada@pod.example", "bob@pod.example", "ada@pod.example"} {
		if err := Remember(data, one, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := Remember(data, other, "local"); err != nil {
		t.Fatal(err)
	}
	got := Recent(data, one)
	if !slices.Equal(got, []string{"ada@pod.example", "bob@pod.example", "local"}) || len(Recent(data, other)) != 1 {
		t.Errorf("recent: %v and %v", got, Recent(data, other))
	}
	ada, bob, local := Account{Pod: Pod{"https://pod.example", "ada"}}, Account{Pod: Pod{"https://pod.example", "bob"}}, Account{Me: localMe}
	for _, tc := range []struct {
		list   []Account
		recent []string
		want   string
	}{
		{[]Account{bob, ada, local}, got, "ada@pod.example"},
		{[]Account{bob, local}, got, "bob@pod.example"}, // ada is gone: the one before
		{[]Account{ada, bob, local}, nil, "ada@pod.example"},
		{[]Account{local}, []string{"eve@pod.example"}, "local"},
	} {
		if a, ok := ChooseAccount(tc.list, tc.recent); !ok || a.Name() != tc.want {
			t.Errorf("of %s after %v: %s", names(tc.list), tc.recent, a.Name())
		}
	}
	if _, ok := ChooseAccount(nil, got); ok {
		t.Error("chose one of none")
	}
	// A record that can't be read is as none.
	if err := os.WriteFile(filepath.Join(data, recentFile), []byte("null"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remember(data, one, "local"); err != nil || len(Recent(data, one)) != 1 {
		t.Errorf("after a broken record: %v %v", err, Recent(data, one))
	}
}

func labels(list []Account) string {
	var out []string
	for _, a := range list {
		out = append(out, a.Label())
	}
	return strings.Join(out, " ")
}

func addLocal(t *testing.T, path string, me Me, hook string) Account {
	t.Helper()
	a, err := AddLocal(path, me, hook)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The first local feed is config.toml's; the others have files, and take
// no publishing settings from anywhere else.
func TestLocalAccounts(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	feed := func(nick, u string) Me { return Me{nick, u, filepath.Join(dir, nick, "twtxt.txt")} }
	first := addLocal(t, p, feed("ada", "https://ada.example/twtxt.txt"), "upload ada")
	if first.Name() != LocalName || first.File != "" {
		t.Errorf("the first: %+v", first)
	}
	if err := SetPublish(p, Publish{Hook: "upload ada", Timeout: dur(5e9), Delay: true, DelayFor: dur(60e9)}); err != nil {
		t.Fatal(err)
	}
	if err := SetArchive(p, Archive{Enabled: false, MaxTwts: 50, Keep: 5}); err != nil {
		t.Fatal(err)
	}
	if err := SetTheme(p, "gruvbox"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(p)
	bea := addLocal(t, p, feed("bea", "https://tilde.example/~bea/twtxt.txt"), "")
	eve := addLocal(t, p, feed("Eve", "https://eve.example/twtxt.txt"), "upload eve")
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Error("config.toml changed")
	}
	if bea.Name() != "local:bea@tilde.example" || eve.Name() != "local:eve@eve.example" || eve.Label() != "Eve@eve.example" {
		t.Errorf("names: %s, %s shown as %s", bea.Name(), eve.Name(), eve.Label())
	}

	use := func(name string) *Config {
		t.Helper()
		cfg, _, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		list, w := cfg.Accounts()
		if len(w) > 0 {
			t.Errorf("warnings: %v", w)
		}
		a, err := FindAccount(list, name)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Use(a)
		return cfg
	}
	if cfg := use("local"); cfg.Publish.Hook != "upload ada" || !cfg.Publish.Delay || cfg.FeedPath() != p {
		t.Errorf("ada: %+v in %s", cfg.Publish, cfg.FeedPath())
	}
	d := Default()
	if cfg := use("bea"); cfg.Me != bea.Me || cfg.Publish != d.Publish || cfg.Archive != d.Archive || cfg.UI.Theme != "gruvbox" || cfg.FeedPath() != bea.File {
		t.Errorf("bea: %+v %+v %+v theme %s in %s", cfg.Me, cfg.Publish, cfg.Archive, cfg.UI.Theme, cfg.FeedPath())
	}
	if err := SetPublish(bea.File, Publish{Hook: "upload bea", Timeout: dur(9e9), DelayFor: dur(60e9)}); err != nil {
		t.Fatal(err)
	}
	if err := SetMeURL(bea.File, "https://bea.example/twtxt.txt"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{bea.Name(), "bea@bea.example", "BEA"} { // its name stays, what's shown doesn't
		if cfg := use(name); cfg.Publish.Hook != "upload bea" || cfg.Account.Name() != bea.Name() {
			t.Errorf("%s: %q %s", name, cfg.Publish.Hook, cfg.Account.Name())
		}
	}
	if cfg := use("eve@eve.example"); cfg.Publish.Hook != "upload eve" {
		t.Errorf("eve: %q", cfg.Publish.Hook)
	}

	// Each has a database.
	if a, b := first.LocalDB("/d"), bea.LocalDB("/d"); a != filepath.Join("/d", "twtxter.db") || b != filepath.Join("/d", "feeds", "bea@tilde.example", "twtxter.db") {
		t.Errorf("databases: %s and %s", a, b)
	}

	// Removing them: a file goes, and config.toml loses [me] and the
	// publish command, nothing else.
	if err := RemoveLocal(p, eve); err != nil {
		t.Fatal(err)
	}
	if err := RemoveLocal(p, first); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if s := string(b); strings.Contains(s, "[me]") || strings.Contains(s, "source of truth") || strings.Contains(s, "upload ada") ||
		!strings.Contains(s, `theme = "gruvbox"`) || !strings.Contains(s, "# Examples:") || !strings.Contains(s, "delay = true") {
		t.Errorf("config.toml:\n%s", s)
	}
	list, _ := listAt(t, p)
	if labels(list) != "bea@bea.example" {
		t.Errorf("left: %s", labels(list))
	}
	if a, err := FindAccount(list, "local"); err != nil || a.Name() != bea.Name() {
		t.Errorf("the only local feed: %s %v", a.Name(), err)
	}
	// The next one is config.toml's again.
	if a := addLocal(t, p, feed("fay", "https://fay.example/twtxt.txt"), ""); a.File != "" {
		t.Errorf("after removing it: %+v", a)
	}
	list, _ = listAt(t, p)
	if _, err := FindAccount(list, "bob"); err == nil || !strings.Contains(err.Error(), "bea@bea.example") {
		t.Errorf("no such account: %v", err)
	}
}

// Accounts that would read the same show their path.
func TestAccountLabels(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	for i, u := range []string{"https://a.example/twtxt.txt", "https://a.example/blog/twtxt.txt", "https://a.example/notes.txt", "https://b.example/twtxt.txt"} {
		addLocal(t, p, Me{"me", u, filepath.Join(dir, string(rune('a'+i)), "twtxt.txt")}, "")
	}
	if err := AddPod(p, Pod{URL: "https://b.example", Nick: "me"}); err != nil {
		t.Fatal(err)
	}
	list, w := listAt(t, p)
	if got := labels(list); got != "me@b.example me@a.example me@a.example/blog me@a.example/notes.txt me@b.example" || len(w) > 0 {
		t.Errorf("labels: %s %v", got, w)
	}
	for name, want := range map[string]int{"me@b.example": 0, "me@a.example/blog": 2, "local:me@b.example": 4, "local": 1} {
		if a, err := FindAccount(list, name); err != nil || a.Name() != list[want].Name() {
			t.Errorf("%s: %s %v", name, a.Name(), err)
		}
	}
	if _, err := FindAccount(list[2:], "local"); err == nil || !strings.Contains(err.Error(), "me@a.example/blog") {
		t.Errorf("local, of several: %v", err)
	}
}

// By hand, two accounts can end up with one feed: only the first is used.
func TestLocalAccountsWithProblems(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	if err := os.MkdirAll(filepath.Join(dir, "feed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "feed"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	addLocal(t, p, Me{"me", "https://me.example/twtxt.txt", filepath.Join(dir, "feed", "twtxt.txt")}, "")
	if err := os.MkdirAll(AccountsDir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"address": "[me]\nnick = 'x'\nurl = 'https://ME.example/twtxt.txt'\nfeed_file = '/x/twtxt.txt'\n",
		"file":    "[me]\nnick = 'y'\nurl = 'https://y.example/twtxt.txt'\nfeed_file = '" + dir + "/link/twtxt.txt'\n",
		"both":    "[me]\nnick = 'z'\n[pod]\nurl = 'https://z.example'\nnick = 'z'\n",
		"half":    "[me]\nnick = 'z'\n",
		"fine":    "[me]\nnick = 'ok'\nurl = 'https://ok.example/twtxt.txt'\nfeed_file = '~/ok/twtxt.txt'\n[publish]\ndelay_for = '1s'\n[ui]\ntheme = 'ansi'\n",
	} {
		if err := os.WriteFile(filepath.Join(AccountsDir(p), name+".toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list, w := listAt(t, p)
	if labels(list) != "me@me.example ok@ok.example" {
		t.Errorf("accounts: %s", labels(list))
	}
	if home, _ := os.UserHomeDir(); list[1].Me.FeedFile != filepath.Join(home, "ok", "twtxt.txt") {
		t.Errorf("feed file: %s", list[1].Me.FeedFile)
	}
	all := strings.Join(w, "\n")
	for _, want := range []string{"address.toml: it has the same address as " + p, "file.toml: it has the same feed file as " + p, "both.toml: it has both", "half.toml: it needs [me] nick", `fine.toml: "ui`, "fine.toml: invalid publish.delay_for"} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning %q:\n%s", want, all)
		}
	}
	if len(w) != 6 {
		t.Errorf("%d warnings:\n%s", len(w), all)
	}
}

// On a shared server the system file's feed stays as it is, and others can
// be added next to it.
func TestLocalAccountsOnASharedServer(t *testing.T) {
	useSystem(t, "[me]\nurl = 'https://tilde.example/~%user/twtxt.txt'\nfeed_file = '%home/public_html/twtxt.txt'\n[publish]\nhook = 'system hook'\n")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	added := addLocal(t, p, Me{"blog", "https://blog.example/twtxt.txt", filepath.Join(dir, "blog", "twtxt.txt")}, "")
	if _, err := os.Stat(p); err == nil || added.File == "" {
		t.Errorf("it wrote config.toml: %+v", added)
	}
	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	list, w := cfg.Accounts()
	if len(list) != 2 || !list[0].System || list[1].System || len(w) > 0 {
		t.Fatalf("accounts: %+v %v", list, w)
	}
	if err := RemoveLocal(p, list[0]); err == nil {
		t.Error("the server's feed was removed")
	}
	cfg.Use(list[0])
	if !cfg.SystemMe || cfg.Publish.Hook != "system hook" {
		t.Errorf("the server's: %v %q", cfg.SystemMe, cfg.Publish.Hook)
	}
	cfg.Use(list[1])
	if cfg.SystemMe || cfg.Publish.Hook != "" || cfg.Me.Nick != "blog" {
		t.Errorf("the other: %v %q %+v", cfg.SystemMe, cfg.Publish.Hook, cfg.Me)
	}

	// Someone's own [me] there: removing it brings the server's back.
	if err := os.WriteFile(p, []byte("[me]\nurl = 'https://own.example/twtxt.txt'\n\n[publish]\nhook = \"\"\"one\ntwo\n\"\"\"\ndelay = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, _ = listAt(t, p)
	if list[0].System {
		t.Fatalf("not their own: %+v", list[0])
	}
	if err := RemoveLocal(p, list[0]); err != nil {
		t.Fatal(err)
	}
	if cfg, _, err = Load(p); err != nil || !cfg.SystemMe || cfg.Publish.Hook != "system hook" || !cfg.Publish.Delay {
		t.Errorf("after removing it: %v %q delay %v %v", cfg.SystemMe, cfg.Publish.Hook, cfg.Publish.Delay, err)
	}
}
