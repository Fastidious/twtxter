package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Writing on a pod: the pod changes your feed and publishes it, so these
// need it to be there. Each change is copied back right after, so it shows
// as the pod has it.

// podWrite has the pod do something, then copies what came of it.
func (s *Service) podWrite(ctx context.Context, do func(context.Context) error) error {
	if s.Pod.Token == "" {
		return errNoToken
	}
	if err := s.podAnswered(do(ctx)); err != nil {
		return s.PodError(err)
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	_, _ = s.pull(ctx, nil) // it's done: if this fails, the next sync shows it
	return nil
}

// PodError says in words why the pod didn't do something.
func (s *Service) PodError(err error) error {
	var gone *pod.Unreachable
	switch {
	case pod.Disconnected(err):
		return fmt.Errorf("%s disconnected this app: connect again", s.Pod.Host())
	case errors.As(err, &gone):
		return fmt.Errorf("can't reach %s (%s)", s.Pod.Host(), gone)
	}
	return err
}

// unsurePost is a twt sent to the pod whose answer never came: it may be
// there.
type unsurePost struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

func (s *Service) podPost(ctx context.Context, text string) (Change, error) {
	if s.Pod.Token == "" {
		return Change{}, s.PodError(errNoToken)
	}
	posted := func(hash string) (Change, error) {
		_ = s.Store.Set(keyPodUnsure, "")
		return Change{Action: "post", Hash: hash, Summary: "posted"}, nil
	}
	// The same twt again, after one whose answer never came: see first
	// whether that one made it.
	var u unsurePost
	if json.Unmarshal([]byte(s.Store.Get(keyPodUnsure)), &u) == nil && u.Text == text {
		hash, err := s.findPosted(ctx, u)
		if err != nil {
			return Change{}, s.PodError(err)
		}
		if hash != "" {
			return posted(hash)
		}
	}
	u = unsurePost{Text: text, At: time.Now()}
	var hash string
	err := s.podWrite(ctx, func(ctx context.Context) (err error) {
		b, _ := json.Marshal(u)
		_ = s.Store.Set(keyPodUnsure, string(b))
		if hash, err = s.Pod.Post(ctx, text); err == nil || pod.Refused(err) || pod.Disconnected(err) {
			_ = s.Store.Set(keyPodUnsure, "")
			return err
		}
		// No answer. It may have been posted all the same.
		found, ferr := s.findPosted(ctx, u)
		if ferr == nil {
			_ = s.Store.Set(keyPodUnsure, "")
			if found != "" {
				hash, err = found, nil
			}
		}
		return err
	})
	if err != nil {
		return Change{}, err
	}
	return posted(hash)
}

// findPosted looks for a twt of yours posted since u was sent, with its
// text, in a fresh copy; "" when there's none.
func (s *Service) findPosted(ctx context.Context, u unsurePost) (string, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if _, err := s.pull(ctx, nil); err != nil {
		return "", err
	}
	own, err := s.Store.Feeds(store.KindOwn)
	if err != nil || len(own) == 0 {
		return "", err
	}
	ts, err := s.Store.FeedTwtsSince(own[0].ID, u.At.Add(-2*time.Minute)) // clocks differ
	if err != nil {
		return "", err
	}
	for _, t := range ts {
		if plainMentions(t.Text) == plainMentions(u.Text) {
			return t.Hash, nil
		}
	}
	return "", nil
}

var fullMention = regexp.MustCompile(`@<([^\s<>]+)\s+[^\s<>]+>`)

// plainMentions is a twt with its mentions as "@nick": the pod may have
// completed one.
func plainMentions(text string) string { return fullMention.ReplaceAllString(text, "@$1") }

func (s *Service) podEdit(ctx context.Context, hash, text string) (Change, error) {
	_, body := twtxt.SplitEdit(text)
	var edited string
	err := s.podWrite(ctx, func(ctx context.Context) (err error) {
		edited, err = s.Pod.Edit(ctx, hash, body)
		return err
	})
	return Change{Action: "edit", Hash: edited, Was: hash, Summary: "edited"}, err
}

func (s *Service) podDelete(ctx context.Context, hash string) (Change, error) {
	err := s.podWrite(ctx, func(ctx context.Context) error { return s.Pod.Delete(ctx, hash) })
	return Change{Action: "delete", Hash: hash, Summary: "deleted"}, err
}

// ReleasePod has the pod publish the twts it holds back now.
func (s *Service) ReleasePod(ctx context.Context) error {
	return s.podWrite(ctx, s.Pod.Release)
}

// podFeed is the feed known at a URL, followed or your own first; nil when
// there's none.
func (s *Service) podFeed(url string) (*store.Feed, error) {
	feeds, err := s.Store.Feeds()
	if err != nil {
		return nil, err
	}
	if f := declaredBy(feeds)[twtxt.NormalizeFeedURL(url)]; f != nil {
		return f, nil
	}
	for _, f := range feeds {
		if twtxt.SameFeedURL(f.URL, url) {
			return f, nil
		}
	}
	return nil, nil
}

func (s *Service) podFollow(ctx context.Context, nick, url string) (Change, error) {
	f, err := s.podFeed(url)
	switch {
	case err != nil:
		return Change{}, err
	case f == nil || f.Kind == store.KindPeek:
	case f.Kind == store.KindOwn:
		return Change{}, errors.New("that's your own feed")
	default:
		return Change{}, fmt.Errorf("you already follow %s", url)
	}
	err = s.podWrite(ctx, func(ctx context.Context) error { return s.Pod.Follow(ctx, url, nick) })
	return Change{Action: "follow", Summary: "followed " + nick}, err
}

func (s *Service) podUnfollow(ctx context.Context, url string) (Change, error) {
	f, err := s.podFeed(url)
	if err != nil {
		return Change{}, err
	}
	if f == nil || f.Kind != store.KindFollow {
		return Change{}, fmt.Errorf("you don't follow %s", url)
	}
	name := f.DisplayNick()
	err = s.podWrite(ctx, func(ctx context.Context) error { return s.Pod.Unfollow(ctx, f.PodID) })
	return Change{Action: "unfollow", Summary: "unfollowed " + name}, err
}

func (s *Service) podRename(ctx context.Context, f *store.Feed, nick string) (Change, error) {
	old := f.DisplayNick()
	err := s.podWrite(ctx, func(ctx context.Context) error { return s.Pod.Follow(ctx, f.URL, nick) })
	return Change{Action: "follow", Summary: "renamed " + old + " → " + nick}, err
}

// podNewFollows returns those of follows the account doesn't follow yet.
func (s *Service) podNewFollows(follows []twtxt.Follow) ([]twtxt.Follow, error) {
	feeds, err := s.Store.Feeds(store.KindOwn, store.KindFollow)
	if err != nil {
		return nil, err
	}
	have, seen := declaredBy(feeds), map[string]bool{}
	var out []twtxt.Follow
	for _, f := range follows {
		u := twtxt.NormalizeFeedURL(f.URL)
		if have[u] != nil || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) podFollowMany(ctx context.Context, follows []twtxt.Follow) (Change, error) {
	fresh, err := s.podNewFollows(follows)
	if err != nil {
		return Change{}, err
	}
	if len(fresh) == 0 {
		return Change{}, ErrFollowAll
	}
	n := 0
	err = s.podWrite(ctx, func(ctx context.Context) error {
		for _, f := range fresh {
			nick := strings.Join(strings.Fields(f.Nick), "_")
			if nick == "" {
				nick = store.HostNick(f.URL)
			}
			err := s.Pod.Follow(ctx, f.URL, nick)
			if pod.Refused(err) {
				continue // not a feed's address: the rest may be
			}
			if err != nil {
				if n > 0 {
					return fmt.Errorf("followed %d of %d feeds, then: %w", n, len(fresh), err)
				}
				return err
			}
			n++
		}
		return nil
	})
	what := "feeds"
	if n == 1 {
		what = "feed"
	}
	return Change{Action: "follow", Summary: fmt.Sprintf("followed %d %s", n, what)}, err
}

// podMetadata is what the copy says of your feed.
func (s *Service) podMetadata() (Metadata, error) {
	own, err := s.Store.Feeds(store.KindOwn)
	if err != nil {
		return Metadata{}, err
	}
	if len(own) == 0 {
		return Metadata{}, fmt.Errorf("your account on %s isn't copied yet", s.Pod.Host())
	}
	m := own[0].Meta
	return Metadata{
		Nick:        m.Nick(),
		URLs:        m.URLs(),
		Avatar:      m.Get("avatar"),
		Description: strings.ReplaceAll(m.Description(), " ", "\n"),
		Links:       m.All("link"),
	}, nil
}

// podSetMetadata saves your feed's description and links, and whether the
// pod names its software in it. The pod decides the rest, such as the nick
// and avatar: they're set on the web.
func (s *Service) podSetMetadata(ctx context.Context, md Metadata) (Change, error) {
	var m twtxt.Metadata
	for _, l := range md.Links {
		m.Add("link", l)
	}
	err := s.podWrite(ctx, func(ctx context.Context) error {
		p, err := s.Pod.Profile(ctx)
		if err != nil {
			return err
		}
		p.Description, p.Links = md.Description, nil
		for _, l := range m.Links() {
			p.Links = append(p.Links, pod.Link{Title: l.Text, URL: l.URL})
		}
		if md.StampClient != nil {
			p.StampClient = md.StampClient
		}
		return s.Pod.SetProfile(ctx, p)
	})
	return Change{Action: "metadata", Summary: "updated your profile"}, err
}
