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
