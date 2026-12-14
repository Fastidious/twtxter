package pod

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Home is where this machine keeps its copy of an account: a folder of its
// own for each, so connecting elsewhere and back loses nothing.
type Home struct{ dir string }

var unsafePath = regexp.MustCompile(`[^a-z0-9._-]+`)

// HomeOf is the folder of nick's account on the pod at u, in dataDir.
func HomeOf(dataDir, u, nick string) Home {
	name := unsafePath.ReplaceAllString(strings.ToLower(Host(u)+"-"+nick), "_")
	return Home{filepath.Join(dataDir, "pods", name)}
}

// DB is the path of its database.
func (h Home) DB() string { return filepath.Join(h.dir, "twtxter.db") }

func (h Home) tokenPath() string { return filepath.Join(h.dir, "token") }

// Token reads the account's token, "" when there's none: the app was
// disconnected.
func (h Home) Token() (string, error) {
	b, err := os.ReadFile(h.tokenPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

// SaveToken keeps the token, for this user's eyes only.
func (h Home) SaveToken(token string) error {
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(h.dir, ".token*") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(token + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), h.tokenPath())
}

// Forget removes the token. The copy of the account stays.
func (h Home) Forget() error {
	if err := os.Remove(h.tokenPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
