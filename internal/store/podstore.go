package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// The copy of an account on a pod: the same tables as a local feed's, with
// the pod as the source of truth. Its changes come in pages (ApplyPod).
// What the person marks here applies at once and waits in the outbox until
// the pod has been told, and nothing the pod says undoes a mark that still
// waits.

// PodTwt is a twt from the pod, ready to store.
type PodTwt struct {
	IncomingTwt
	FeedID         int64 // the pod's number for its feed
	Archived, Held bool
}

// PodPage is a page of what changed on the pod.
type PodPage struct {
	Feeds   []pod.Feed
	Twts    []PodTwt
	Gone    []pod.Gone
	Account *pod.Account
	// KV is saved with the page, such as the cursor to carry on from.
	KV map[string]string
	// First: the last page of the first copy, so it has every twt of the
	// account's feeds.
	First bool
	// FeedID, set, is the feed (the pod's number) that this is a page of,
	// Cursor where the page ended, and Whole that it was the last.
	FeedID int64
	Cursor string
	Whole  bool
}

// PodResult is what a page brought.
type PodResult struct {
	New     []int64 // IDs of new twts
	Changed bool    // something is different from before
}

// ApplyPod stores a page of changes, all or nothing.
func (s *Store) ApplyPod(ctx context.Context, p PodPage) (PodResult, error) {
	var res PodResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	now := unix(time.Now())
	a := podTx{tx: tx, now: now, res: &res}
	for _, f := range p.Feeds {
		if _, err := a.feed(f); err != nil {
			return res, err
		}
	}
	if err := a.twts(p.Twts); err != nil {
		return res, err
	}
	gone, err := a.gone(p.Gone)
	if err != nil {
		return res, err
	}
	if p.Account != nil {
		if err := a.account(p.Account, p.First); err != nil {
			return res, err
		}
	}
	if p.FeedID != 0 {
		if _, err := tx.Exec(`UPDATE feeds SET page = ?, whole = CASE WHEN ? THEN 1 ELSE whole END WHERE pod_id = ?`, p.Cursor, p.Whole, p.FeedID); err != nil {
			return res, err
		}
	}
	if gone {
		if _, err := tx.Exec(purgeDead); err != nil {
			return res, err
		}
	}
	for k, v := range p.KV {
		if _, err := tx.Exec(setKV, k, v); err != nil {
			return res, err
		}
	}
	return res, tx.Commit()
}

type podTx struct {
	tx  *sql.Tx
	now int64
	res *PodResult
}

// exec runs a statement, noting whether it changed any row.
func (a *podTx) exec(q string, args ...any) (int64, error) {
	r, err := a.tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	if n > 0 {
		a.res.Changed = true
	}
	return n, nil
}

// feed stores what the pod says of a feed, and returns its ID here.
func (a *podTx) feed(f pod.Feed) (int64, error) {
	kind, nick := KindPeek, f.As
	switch f.Sub {
	case "own":
		kind, nick = KindOwn, f.Nick
	case "follow":
		kind = KindFollow
	}
	meta := podMeta(f)
	var id, podID int64
	err := a.tx.QueryRow(`SELECT id, pod_id FROM feeds WHERE pod_id = ?`, f.ID).Scan(&id, &podID)
	if errors.Is(err, sql.ErrNoRows) {
		// The pod may number a feed anew: it's the same feed.
		err = a.tx.QueryRow(`SELECT id, pod_id FROM feeds WHERE url = ?`, f.URL).Scan(&id, &podID)
	} else if err == nil {
		// The feed may have moved to where another was, now part of it.
		_, err = a.exec(`DELETE FROM feeds WHERE url = ? AND id != ?`, f.URL, id)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		a.res.Changed = true
		r, err := a.tx.Exec(`INSERT INTO feeds(url, kind, nick, meta_nick, hash_url, meta, error, pod_id, on_pod, archives, status, last_fetch, last_ok)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 200, ?, ?)`, f.URL, kind, nick, f.Nick, f.HashURL, meta, f.Error, f.ID, f.Local, f.Archives, a.now, a.now)
		if err != nil {
			return 0, err
		}
		return r.LastInsertId()
	case err != nil:
		return 0, err
	}
	if podID != f.ID {
		if _, err := a.exec(`UPDATE feeds SET pod_id = ?, whole = 0, page = '' WHERE id = ?`, f.ID, id); err != nil {
			return 0, err
		}
	}
	_, err = a.exec(`UPDATE feeds SET url = ?2, kind = ?3, nick = ?4, meta_nick = ?5, hash_url = ?6, meta = ?7, error = ?8, on_pod = ?9, archives = ?10
		WHERE id = ?1 AND (url, kind, nick, meta_nick, hash_url, meta, error, on_pod, archives) IS NOT (?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)`,
		id, f.URL, string(kind), nick, f.Nick, f.HashURL, meta, f.Error, f.Local, f.Archives)
	return id, err
}

// podMeta is a feed's metadata as its own file would have it.
func podMeta(f pod.Feed) string {
	var m twtxt.Metadata
	add := func(key, value string) {
		if value != "" {
			m.Add(key, value)
		}
	}
	add("nick", f.Nick)
	add("url", f.HashURL)
	add("avatar", f.Avatar)
	add("description", f.Description)
	add("type", f.Kind)
	for _, l := range f.Links {
		add("link", l.Title+" "+l.URL)
	}
	if f.Following > 0 {
		add("following", strconv.Itoa(f.Following))
	}
	b, _ := json.Marshal(m.Fields)
	return string(b)
}

// twts stores twts. New ones count as read until the account says
// otherwise: it names all that aren't.
func (a *podTx) twts(twts []PodTwt) error {
	if len(twts) == 0 {
		return nil
	}
	feeds := map[int64]int64{}
	for _, t := range twts {
		id, ok := feeds[t.FeedID]
		if !ok {
			err := a.tx.QueryRow(`SELECT id FROM feeds WHERE pod_id = ?`, t.FeedID).Scan(&id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			feeds[t.FeedID] = id
		}
		if id == 0 {
			continue // a feed the pod didn't name: nothing to show it under
		}
		// What left the feed for an archive isn't in the feed itself.
		n, err := a.exec(`UPDATE twts SET present = ?3, archived = ?4, held = ?5
			WHERE feed_id = ?1 AND hash = ?2 AND (present, archived, held) IS NOT (?3, ?4, ?5)`, id, t.Hash, !t.Archived, t.Archived, t.Held)
		if err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		r, err := a.tx.Exec(`INSERT OR IGNORE INTO twts(feed_id, hash, hash_version, created, ts_raw, text, subject, present, archived, held, first_seen)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, t.Hash, t.HashVersion, t.Created.Unix(), t.TSRaw, t.Text, t.Subject, !t.Archived, t.Archived, t.Held, a.now)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			continue
		}
		a.res.Changed = true
		id, _ = r.LastInsertId()
		a.res.New = append(a.res.New, id)
		if _, err := a.tx.Exec(`INSERT OR IGNORE INTO read_state(hash, at) VALUES (?, ?)`, t.Hash, a.now); err != nil {
			return err
		}
	}
	return nil
}

// gone marks twts as no longer in their feeds, and reports whether any of
// them was here.
func (a *podTx) gone(gone []pod.Gone) (bool, error) {
	any := false
	for _, g := range gone {
		n, err := a.exec(`UPDATE twts SET present = 0, archived = 0, held = 0
			WHERE feed_id = (SELECT id FROM feeds WHERE pod_id = ?) AND hash = ? AND (present = 1 OR archived = 1)`, g.FeedID, g.Hash)
		if err != nil {
			return any, err
		}
		any = any || n > 0
	}
	return any, nil
}

// account makes what's kept of the person's side match the pod's.
func (a *podTx) account(acc *pod.Account, first bool) error {
	if acc.Feeds != nil {
		ids := make([]int64, 0, len(acc.Feeds))
		for _, f := range acc.Feeds {
			id, err := a.feed(f)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		// The rest are neither followed nor on the pod any more. Their twts
		// stay for the conversations they're in, but new ones don't come:
		// following one again means loading all of it again.
		if _, err := a.exec(`UPDATE feeds SET kind = 'peek', nick = '', on_pod = 0, whole = 0, page = ''
			WHERE id NOT IN (SELECT value FROM json_each(?)) AND (kind != 'peek' OR on_pod = 1 OR nick != '')`, jsonOf(ids)); err != nil {
			return err
		}
		if first {
			if _, err := a.tx.Exec(`UPDATE feeds SET whole = 1 WHERE id IN (SELECT value FROM json_each(?))`, jsonOf(ids)); err != nil {
				return err
			}
		}
	}
	unread := jsonOf(acc.Unread)
	if _, err := a.exec(`DELETE FROM read_state WHERE hash IN (SELECT value FROM json_each(?))
		AND hash NOT IN (SELECT key FROM outbox WHERE kind = ? AND is_on = 1)`, unread, MarkedRead); err != nil {
		return err
	}
	if _, err := a.exec(`INSERT OR IGNORE INTO read_state(hash, at) SELECT DISTINCT t.hash, ? FROM twts t
		WHERE NOT EXISTS (SELECT 1 FROM read_state r WHERE r.hash = t.hash)
		AND t.hash NOT IN (SELECT value FROM json_each(?))
		AND t.hash NOT IN (SELECT key FROM outbox WHERE kind = ? AND is_on = 0)`, a.now, unread, MarkedRead); err != nil {
		return err
	}
	feeds := make([]string, len(acc.MutedFeeds))
	for i, u := range acc.MutedFeeds {
		feeds[i] = twtxt.NormalizeFeedURL(u)
	}
	return errors.Join(a.match(MarkedBookmark, acc.Bookmarks), a.match(MarkedMuteFeed, feeds), a.match(MarkedMuteThread, acc.MutedThreads))
}

// match makes the marks of a kind those the pod has, but for what waits in
// the outbox.
func (a *podTx) match(kind string, have []string) error {
	m := marks[kind]
	if _, err := a.exec(`DELETE FROM `+m.in+` AND `+m.key+` NOT IN (SELECT value FROM json_each(?1))
		AND `+m.key+` NOT IN (SELECT key FROM outbox WHERE kind = ?2 AND is_on = 1)`, jsonOf(have), kind); err != nil {
		return err
	}
	_, err := a.exec(`INSERT OR IGNORE INTO `+m.into+` SELECT `+m.row+` FROM (SELECT value AS k, ?3 AS now FROM json_each(?1))
		WHERE k NOT IN (SELECT key FROM outbox WHERE kind = ?2 AND is_on = 0)`, jsonOf(have), kind, a.now)
	return err
}

func jsonOf[T any](v []T) string {
	if v == nil {
		return "[]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// ResetPod forgets the feeds and twts copied, to copy them again. Marks
// the pod hasn't been told stay in the outbox.
func (s *Store) ResetPod(keys ...string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// What's kept of a feed's archives goes by its ID, which another feed
	// may get next.
	for _, q := range []string{`DELETE FROM feeds`, `DELETE FROM kv WHERE key LIKE 'archive-next:%'`} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	for _, k := range keys {
		if _, err := tx.Exec(`DELETE FROM kv WHERE key = ?`, k); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PodFeed is a feed to load from the pod, from the page after Cursor.
type PodFeed struct {
	PodID  int64
	Cursor string
}

// PodFeedsToLoad are the account's feeds whose older twts aren't here yet:
// just followed, or new on the pod.
func (s *Store) PodFeedsToLoad() ([]PodFeed, error) {
	rows, err := s.db.Query(`SELECT pod_id, page FROM feeds WHERE whole = 0 AND pod_id != 0 AND (kind != 'peek' OR on_pod = 1) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PodFeed
	for rows.Next() {
		var f PodFeed
		if err := rows.Scan(&f.PodID, &f.Cursor); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// PodPageCursor is where the last page loaded of a feed ended.
func (s *Store) PodPageCursor(podID int64) string {
	var c string
	_ = s.db.QueryRow(`SELECT page FROM feeds WHERE pod_id = ?`, podID).Scan(&c)
	return c
}

// FeedByPodID returns the feed the pod has this number for.
func (s *Store) FeedByPodID(id int64) (*Feed, error) {
	return scanFeed(s.db.QueryRow(`SELECT `+feedCols+` FROM feeds f WHERE f.pod_id = ?`, id))
}

// HeldHashes are your twts waiting to be published, oldest first.
func (s *Store) HeldHashes() ([]string, error) {
	return s.strings(`SELECT hash FROM twts WHERE held = 1 ORDER BY created, id`)
}

// UnknownBookmarks are bookmarked twts that aren't here.
func (s *Store) UnknownBookmarks() ([]string, error) {
	return s.strings(`SELECT hash FROM bookmarks b WHERE NOT EXISTS (SELECT 1 FROM twts t WHERE t.hash = b.hash) ORDER BY hash`)
}

func (s *Store) strings(q string, args ...any) ([]string, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Marks.

// Kinds of marks in the outbox.
const (
	MarkedRead       = "read"
	MarkedBookmark   = "bookmark"
	MarkedMuteFeed   = "mute-feed"
	MarkedMuteThread = "mute-thread"
)

// Mark is a mark the pod hasn't been told: Key is a twt's hash, a
// conversation's, or a feed's URL (normalized).
type Mark struct {
	ID   int64
	Kind string
	Key  string
	On   bool
}

// marks says where each kind is kept: the rows (in) and their column
// (key), and how to add one (into, row) given k, its key, and now.
var marks = map[string]struct{ in, key, into, row string }{
	MarkedRead:       {"read_state WHERE 1", "hash", "read_state(hash, at)", "k, now"},
	MarkedBookmark:   {"bookmarks WHERE 1", "hash", "bookmarks(hash, at)", "k, now"},
	MarkedMuteFeed:   {"mutes WHERE kind = 'feed'", "value", "mutes(kind, value)", "'feed', k"},
	MarkedMuteThread: {"mutes WHERE kind = 'thread'", "value", "mutes(kind, value)", "'thread', k"},
}

// Mark sets or clears marks here and has them wait for the pod to be told,
// leaving out those that were so already.
func (s *Store) Mark(kind string, on bool, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	m := marks[kind]
	q, now := `DELETE FROM `+m.in+` AND `+m.key+` = ?1 AND ?2 > 0`, unix(time.Now())
	if on {
		q = `INSERT OR IGNORE INTO ` + m.into + ` SELECT ` + m.row + ` FROM (SELECT ?1 AS k, ?2 AS now)`
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	apply, err := tx.Prepare(q)
	if err != nil {
		return err
	}
	defer apply.Close()
	for _, k := range keys {
		r, err := apply.Exec(k, now)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			continue
		}
		// A new number each time: a mark sent meanwhile isn't this one.
		if _, err := tx.Exec(`DELETE FROM outbox WHERE kind = ? AND key = ?`, kind, k); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO outbox(kind, key, is_on) VALUES (?, ?, ?)`, kind, k, on); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Outbox lists marks the pod hasn't been told, oldest first, after the one
// with an ID.
func (s *Store) Outbox(after int64, limit int) ([]Mark, error) {
	rows, err := s.db.Query(`SELECT id, kind, key, is_on FROM outbox WHERE id > ? ORDER BY id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mark
	for rows.Next() {
		var m Mark
		if err := rows.Scan(&m.ID, &m.Kind, &m.Key, &m.On); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Sent takes marks the pod was told out of the outbox.
func (s *Store) Sent(ids ...int64) error {
	_, err := s.db.Exec(`DELETE FROM outbox WHERE id IN (SELECT value FROM json_each(?))`, jsonOf(ids))
	return err
}

// Waiting is how many marks the pod hasn't been told.
func (s *Store) Waiting() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM outbox`).Scan(&n)
	return n
}
