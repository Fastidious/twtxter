package store

import (
	"strings"
	"time"

	"git.mills.io/fastidious/twtxter/search"
	"git.mills.io/fastidious/twtxter/twtxt"
)

const twtCols = `t.id, t.feed_id, t.hash, t.hash_version, t.created, t.ts_raw, t.text, t.subject, t.present, t.archived, t.first_seen,
	f.url, f.kind, CASE WHEN f.nick != '' THEN f.nick ELSE f.meta_nick END,
	EXISTS(SELECT 1 FROM read_state r WHERE r.hash = t.hash),
	EXISTS(SELECT 1 FROM bookmarks b WHERE b.hash = t.hash)`

func scanTwt(sc interface{ Scan(...any) error }) (*Twt, error) {
	var t Twt
	var created, firstSeen int64
	if err := sc.Scan(&t.ID, &t.FeedID, &t.Hash, &t.HashVersion, &created, &t.TSRaw, &t.Text, &t.Subject,
		&t.Present, &t.Archived, &firstSeen, &t.FeedURL, &t.FeedKind, &t.Nick, &t.Read, &t.Marked); err != nil {
		return nil, err
	}
	if ts, err := twtxt.ParseTimestamp(t.TSRaw); err == nil {
		t.Created = ts
	} else {
		t.Created = time.Unix(created, 0)
	}
	t.FirstSeen = fromUnix(firstSeen)
	if t.Nick == "" {
		t.Nick = HostNick(t.FeedURL)
	}
	return &t, nil
}

func (s *Store) queryTwts(q string, args ...any) ([]*Twt, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Twt
	for rows.Next() {
		t, err := scanTwt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AllTwts loads every stored twt, newest first.
func (s *Store) AllTwts() ([]*Twt, error) {
	return s.queryTwts(`SELECT ` + twtCols + ` FROM twts t JOIN feeds f ON f.id = t.feed_id ORDER BY t.created DESC, t.id DESC`)
}

// FeedTwtsSince loads a feed's current twts written since t, newest first.
func (s *Store) FeedTwtsSince(feedID int64, t time.Time) ([]*Twt, error) {
	return s.queryTwts(`SELECT `+twtCols+` FROM twts t JOIN feeds f ON f.id = t.feed_id
		WHERE t.feed_id = ? AND t.created >= ? AND t.present = 1 ORDER BY t.created DESC, t.id DESC`, feedID, t.Unix())
}

// TwtsByIDs loads specific twts.
func (s *Store) TwtsByIDs(ids []int64) ([]*Twt, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return s.queryTwts(`SELECT `+twtCols+` FROM twts t JOIN feeds f ON f.id = t.feed_id WHERE t.id IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) ORDER BY t.created DESC`, args...)
}

// Search finds the twts a search asks for, at most limit: those whose
// text has its words, best first, or without words the newest first.
// Twts that left their feed (kept only for their conversation) aren't
// found.
func (s *Store) Search(q search.Query, limit int) ([]int64, error) {
	if q.Empty() {
		return nil, nil
	}
	from, order := "twts t", "t.created DESC, t.id DESC"
	where := []string{"(t.present = 1 OR t.archived = 1)"}
	var args []any
	if q.Words != "" {
		match := ftsQuery(q.Words)
		if match == "" {
			return nil, nil
		}
		from, order = "twts_fts JOIN twts t ON t.id = twts_fts.rowid", "rank"
		where = append(where, "twts_fts MATCH ?")
		args = append(args, match)
	}
	for _, tag := range q.Tags {
		where = append(where, "t.id IN (SELECT twt_id FROM tags WHERE tag = ?)")
		args = append(args, tag)
	}
	if q.From != "" {
		where = append(where, "t.feed_id IN (SELECT id FROM feeds WHERE lower(nick) = lower(?) OR lower(meta_nick) = lower(?))")
		args = append(args, q.From, q.From)
	}
	if !q.Since.IsZero() {
		where = append(where, "t.created >= ?")
		args = append(args, q.Since.Unix())
	}
	if !q.Until.IsZero() {
		where = append(where, "t.created < ?")
		args = append(args, q.Until.Unix())
	}
	args = append(args, limit)
	rows, err := s.db.Query("SELECT t.id FROM "+from+" WHERE "+strings.Join(where, " AND ")+" ORDER BY "+order+" LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ftsQuery turns user input into a safe FTS5 query: every term is quoted
// (so punctuation can't produce syntax errors) and the last one is a prefix.
func ftsQuery(q string) string {
	terms := strings.Fields(q)
	for i, t := range terms {
		t = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
		if i == len(terms)-1 {
			t += "*"
		}
		terms[i] = t
	}
	return strings.Join(terms, " ")
}

// HashesOf returns the twt hashes of all feeds of a kind.
func (s *Store) HashesOf(kind FeedKind) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT t.hash FROM twts t JOIN feeds f ON f.id = t.feed_id WHERE f.kind = ?`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out[h] = true
	}
	return out, rows.Err()
}

// OldestTwt returns the creation time of the oldest stored twt of a feed.
func (s *Store) OldestTwt(feedID int64) time.Time {
	var n int64
	_ = s.db.QueryRow(`SELECT COALESCE(MIN(created), 0) FROM twts WHERE feed_id = ?`, feedID).Scan(&n)
	return fromUnix(n)
}
