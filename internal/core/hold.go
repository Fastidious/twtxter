package core

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Holding (publish.delay): new twts and replies are saved to your feed
// right away but published only once publish.delay_for has passed, so you
// can still edit or delete them before anyone sees them, or replies to
// them. Anything else that changes your feed meanwhile waits too:
// publishing it would publish them. The hold is kept in the store, so it
// survives a restart, and the twtxter in the background (ctrl+z) publishes
// it on time.

const keyHold = "publish_hold"

// Hold is a publish waiting for its time.
type Hold struct {
	Until time.Time `json:"until"`
	// Change is what the hook is told when the hold is published.
	Change Change `json:"change"`
	// Hashes are the held twts: posted while holding (or edited since),
	// in the order they were posted.
	Hashes []string `json:"hashes,omitempty"`
}

// Left is how long until the hold is published.
func (h Hold) Left(now time.Time) time.Duration { return max(h.Until.Sub(now), 0) }

// Due reports whether the hold should be published now.
func (h Hold) Due(now time.Time) bool { return !now.Before(h.Until) }

// Holding returns the publish being held, if any.
func (s *Service) Holding() (Hold, bool) {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	h := s.loadHold()
	if h == nil || s.Pod != nil && h.Due(time.Now()) {
		return Hold{}, false // a pod publishes by itself, on time
	}
	return *h, true
}

// Held reports whether the twt with this hash is waiting to be published.
func (s *Service) Held(hash string) bool {
	h, ok := s.Holding()
	return ok && hash != "" && slices.Contains(h.Hashes, hash)
}

// HoldChange decides whether a change just saved to your feed waits before
// it is published, and if so adds it to the hold. A new twt or reply waits
// when publish.delay is on (and there is a hook to wait for); while one
// waits, every other change waits with it. New twts and edits of held twts
// restart the wait, so each gets the full delay.
//
// Deleting the last held twt leaves nothing worth waiting for: the hold is
// then due right away.
func (s *Service) HoldChange(ch Change, now time.Time) (Hold, bool) {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	h := s.loadHold()
	if h == nil {
		if ch.Action != "post" || !s.Cfg.Publish.Delay || strings.TrimSpace(s.Cfg.Publish.Hook) == "" {
			return Hold{}, false
		}
		h = &Hold{}
	}
	restart := false
	switch ch.Action {
	case "post":
		if ch.Hash != "" {
			h.Hashes = append(h.Hashes, ch.Hash)
		}
		restart = true
	case "edit":
		if i := slices.Index(h.Hashes, ch.Was); i >= 0 && ch.Was != "" {
			h.Hashes[i] = ch.Hash
			restart = true
		}
	case "delete":
		h.Hashes = slices.DeleteFunc(h.Hashes, func(x string) bool { return x == ch.Hash })
	}
	switch {
	case len(h.Hashes) == 0:
		h.Until = now
	case restart:
		h.Until = now.Add(s.Cfg.Publish.DelayFor.Duration)
	}
	// What the hook is told: a post of the newest held twt or, with none
	// left, the change that removed them.
	files := h.Change.Files
	for _, f := range ch.Files {
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	if n := len(h.Hashes); n > 0 {
		h.Change = Change{Action: "post", Hash: h.Hashes[n-1], Summary: "posted"}
	} else {
		h.Change = Change{Action: ch.Action, Hash: ch.Hash, Summary: ch.Summary}
	}
	h.Change.Files = files
	s.saveHold(h)
	return *h, true
}

// Release ends the hold, returning what to publish now.
func (s *Service) Release() (Change, bool) {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	h := s.loadHold()
	if h == nil {
		return Change{}, false
	}
	s.saveHold(nil)
	return h.Change, true
}

// loadHold reads the hold once per Service (holdMu held); nil when there
// is none.
func (s *Service) loadHold() *Hold {
	if !s.holdLoaded {
		s.holdLoaded = true
		s.hold = nil
		if v := s.Store.Get(keyHold); v != "" {
			var h Hold
			if json.Unmarshal([]byte(v), &h) == nil {
				s.hold = &h
			}
		}
	}
	if s.hold == nil {
		return nil
	}
	h := *s.hold
	h.Hashes = slices.Clone(h.Hashes)
	h.Change.Files = slices.Clone(h.Change.Files)
	return &h
}

// saveHold stores h (nil: no hold) (holdMu held).
func (s *Service) saveHold(h *Hold) {
	s.hold, s.holdLoaded = h, true
	v := ""
	if h != nil {
		b, _ := json.Marshal(h)
		v = string(b)
	}
	_ = s.Store.Set(keyHold, v)
}

// published records a successful publish of the feed as it was at
// change gen: unless the feed changed since, nothing is unpublished or
// held any more.
func (s *Service) published(gen uint64, entries int) {
	s.setPublishedEntries(entries)
	if s.gen.Load() != gen {
		return
	}
	s.setUnpublished(false)
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	if s.loadHold() != nil {
		s.saveHold(nil)
	}
}
