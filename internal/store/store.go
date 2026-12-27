// Package store persists feeds, twts and user state in SQLite.
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite" // the "sqlite" driver, pure Go

	"git.mills.io/fastidious/twtxter/search"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// FeedKind distinguishes the user's own feed, followed feeds and "peek"
// feeds fetched only for discovery, mentions and thread gap-filling.
type FeedKind string

const (
	KindOwn    FeedKind = "own"
	KindFollow FeedKind = "follow"
	KindPeek   FeedKind = "peek"
)

// Feed is a known feed and its fetch state.
type Feed struct {
	ID              int64
	URL             string
	Kind            FeedKind
	Nick            string // local nick (from your "# follow" line)
	MetaNick        string // the feed's own "# nick"
	HashURL         string
	Meta            twtxt.Metadata
	ETag            string
	LastModified    string
	LastFetch       time.Time
	LastOK          time.Time
	Status          int
	Error           string
	NextFetch       time.Time
	Failures        int
	PendingRedirect string
	NickChange      string // MetaNick differs from Nick and the user hasn't decided yet
	CertChange      string // Gemini server ("host:port") whose new certificate was refused; the user decides
	TwtCount        int
	LastTwt         time.Time
	Unread          int

	// Of a feed copied from a pod (see podstore.go): the pod's number for
	// it, whether someone on the pod writes it, and whether it has
	// archives the pod can load.
	PodID    int64
	OnPod    bool
	Archives bool
}

// DisplayNick is the best name to show for the feed.
func (f *Feed) DisplayNick() string {
	switch {
	case f.Nick != "":
		return f.Nick
	case f.MetaNick != "":
		return f.MetaNick
	}
	return HostNick(f.URL)
}

// HostNick derives a nick from a URL's host, e.g. "example.com".
func HostNick(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/:"); i >= 0 {
		u = u[:i]
	}
	return u
}

// AddressLess orders feed URLs by address, whatever their scheme. Lists
// sorted by nick use it for feeds with the same one: nicks aren't unique,
// and the feeds come from maps, so they'd swap places at random.
func AddressLess(a, b string) bool {
	address := func(u string) string {
		if i := strings.Index(u, "://"); i >= 0 {
			u = u[i+3:]
		}
		return strings.ToLower(strings.TrimPrefix(u, "www."))
	}
	if x, y := address(a), address(b); x != y {
		return x < y
	}
	return a < b
}

// Twt is a stored twt joined with its feed and user state.
type Twt struct {
	ID          int64
	FeedID      int64
	Hash        string
	HashVersion int
	Created     time.Time // original offset preserved
	TSRaw       string
	Text        string
	Subject     string // subject hash, if any
	Present     bool
	Archived    bool
	FirstSeen   time.Time

	FeedURL  string
	FeedKind FeedKind
	Nick     string
	Read     bool
	Marked   bool // bookmarked
}

// Store wraps the SQLite database.
type Store struct {
	db *sql.DB
}

// Open opens (creating and migrating) the database at path. Use ":memory:"
// for tests.
func Open(path string) (*Store, error) {
	dsn := path
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		dsn = "file:" + path
	}
	// Transactions lock from their start (_txlock): one that locked only on
	// its first write would fail, not wait, when another twtxter wrote since.
	dsn += "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; keeps SQLite simple and BUSY-free
	s := &Store{db: db}
	// Making a new file a WAL one doesn't wait while another twtxter does the
	// same (busy_timeout is for the rest).
	err = s.migrate()
	for end := time.Now().Add(5 * time.Second); busy(err) && time.Now().Before(end); err = s.migrate() {
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// busy reports whether an error is that something else has the database.
func busy(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == 5 // SQLITE_BUSY
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

var migrations = []string{
	`CREATE TABLE feeds (
		id INTEGER PRIMARY KEY,
		url TEXT NOT NULL UNIQUE,
		kind TEXT NOT NULL,
		nick TEXT NOT NULL DEFAULT '',
		meta_nick TEXT NOT NULL DEFAULT '',
		hash_url TEXT NOT NULL DEFAULT '',
		meta TEXT NOT NULL DEFAULT '[]',
		etag TEXT NOT NULL DEFAULT '',
		last_modified TEXT NOT NULL DEFAULT '',
		last_fetch INTEGER NOT NULL DEFAULT 0,
		last_ok INTEGER NOT NULL DEFAULT 0,
		status INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		next_fetch INTEGER NOT NULL DEFAULT 0,
		failures INTEGER NOT NULL DEFAULT 0,
		pending_redirect TEXT NOT NULL DEFAULT '',
		nick_change TEXT NOT NULL DEFAULT '',
		nick_ack TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE twts (
		id INTEGER PRIMARY KEY,
		feed_id INTEGER NOT NULL REFERENCES feeds(id) ON DELETE CASCADE,
		hash TEXT NOT NULL,
		hash_version INTEGER NOT NULL,
		created INTEGER NOT NULL,
		ts_raw TEXT NOT NULL,
		text TEXT NOT NULL,
		subject TEXT NOT NULL DEFAULT '',
		present INTEGER NOT NULL DEFAULT 1,
		archived INTEGER NOT NULL DEFAULT 0,
		first_seen INTEGER NOT NULL,
		UNIQUE(feed_id, hash)
	);
	CREATE INDEX twts_hash ON twts(hash);
	CREATE INDEX twts_subject ON twts(subject) WHERE subject != '';
	CREATE INDEX twts_created ON twts(created);
	CREATE TABLE mentions (
		twt_id INTEGER NOT NULL REFERENCES twts(id) ON DELETE CASCADE,
		target TEXT NOT NULL,
		PRIMARY KEY (twt_id, target)
	);
	CREATE INDEX mentions_target ON mentions(target);
	CREATE TABLE read_state (hash TEXT PRIMARY KEY, at INTEGER NOT NULL);
	CREATE TABLE bookmarks (hash TEXT PRIMARY KEY, at INTEGER NOT NULL);
	CREATE TABLE mutes (kind TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (kind, value));
	CREATE TABLE kv (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE VIRTUAL TABLE twts_fts USING fts5(text, content='twts', content_rowid='id', tokenize='unicode61 remove_diacritics 2');
	CREATE TRIGGER twts_ai AFTER INSERT ON twts BEGIN
		INSERT INTO twts_fts(rowid, text) VALUES (new.id, new.text);
	END;
	CREATE TRIGGER twts_ad AFTER DELETE ON twts BEGIN
		INSERT INTO twts_fts(twts_fts, rowid, text) VALUES ('delete', old.id, old.text);
	END;
	CREATE TRIGGER twts_au AFTER UPDATE OF text ON twts BEGIN
		INSERT INTO twts_fts(twts_fts, rowid, text) VALUES ('delete', old.id, old.text);
		INSERT INTO twts_fts(rowid, text) VALUES (new.id, new.text);
	END;`,
	// Gemini certificates trusted on first use, and the alert a feed shows
	// when its server's certificate changed.
	`ALTER TABLE feeds ADD COLUMN cert_change TEXT NOT NULL DEFAULT '';
	CREATE TABLE tls_pins (
		server TEXT PRIMARY KEY,
		fingerprint TEXT NOT NULL,
		not_after INTEGER NOT NULL,
		trusted_at INTEGER NOT NULL,
		pending TEXT NOT NULL DEFAULT '',
		pending_not_after INTEGER NOT NULL DEFAULT 0
	);`,
	// Until v0.2.0, following a feed by another name than its nick was
	// flagged as a nick change; those flags can't be told from real ones.
	`UPDATE feeds SET nick_change = ''`,
	// Feeds v0.1.x couldn't fetch for their Gemini or Gopher URL wait out
	// that failure's backoff; fetch them at the next sync instead.
	`UPDATE feeds SET next_fetch = 0, failures = 0
		WHERE error LIKE 'unsupported URL "gemini://%' OR error LIKE 'unsupported URL "gopher://%'`,
	// Twts gone from their feed, which ApplyFeed purges unless needed.
	`CREATE INDEX twts_dead ON twts(hash) WHERE present = 0 AND archived = 0`,
	// The twt each of your conversation replies answers: the reply itself
	// carries only the conversation's subject.
	`CREATE TABLE reply_to (hash TEXT PRIMARY KEY, parent TEXT NOT NULL)`,
	// Replies in conversation sit at the top level again, so nothing needs
	// to know which twt each of yours answers.
	`DROP TABLE reply_to`,
	// An account on a pod, copied (see podstore.go). whole: every twt the
	// pod has of the feed is here, and page is where its last page ended.
	// outbox holds the marks the pod hasn't been told yet, the last of each.
	`ALTER TABLE feeds ADD COLUMN pod_id INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE feeds ADD COLUMN on_pod INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE feeds ADD COLUMN archives INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE feeds ADD COLUMN whole INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE feeds ADD COLUMN page TEXT NOT NULL DEFAULT '';
	CREATE UNIQUE INDEX feeds_pod ON feeds(pod_id) WHERE pod_id != 0;
	ALTER TABLE twts ADD COLUMN held INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE outbox (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL,
		key TEXT NOT NULL,
		is_on INTEGER NOT NULL,
		UNIQUE (kind, key)
	);`,
	// #tags, as search.Tag keys them, for a search to find a tag and only
	// it. Triggers keep them with each twt's text, through twt_tags.
	`CREATE TABLE tags (
		tag TEXT NOT NULL,
		twt_id INTEGER NOT NULL REFERENCES twts(id) ON DELETE CASCADE,
		PRIMARY KEY (tag, twt_id)
	) WITHOUT ROWID;
	CREATE INDEX tags_twt ON tags(twt_id);
	CREATE TRIGGER tags_ai AFTER INSERT ON twts BEGIN
		INSERT OR IGNORE INTO tags(tag, twt_id) SELECT value, new.id FROM json_each(twt_tags(new.text));
	END;
	CREATE TRIGGER tags_au AFTER UPDATE OF text ON twts BEGIN
		DELETE FROM tags WHERE twt_id = old.id;
		INSERT OR IGNORE INTO tags(tag, twt_id) SELECT value, new.id FROM json_each(twt_tags(new.text));
	END;
	INSERT OR IGNORE INTO tags(tag, twt_id) SELECT j.value, t.id FROM twts t, json_each(twt_tags(t.text)) j;`,
}

// twt_tags(text) is the #tags of a twt's text, as a JSON array of
// search.Tag keys, for the tags table's triggers.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("twt_tags", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		var text string
		switch v := args[0].(type) {
		case string:
			text = v
		case []byte:
			text = string(v)
		}
		tags := search.TagsOf(text)
		if tags == nil {
			return "[]", nil
		}
		b, err := json.Marshal(tags)
		return string(b), err
	})
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for v < len(migrations) {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		// Another twtxter may have got here first.
		if err := tx.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v >= len(migrations) {
			tx.Rollback()
			return err
		}
		i := v
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		v++
	}
	return nil
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

const feedCols = `f.id, f.url, f.kind, f.nick, f.meta_nick, f.hash_url, f.meta, f.etag, f.last_modified,
	f.last_fetch, f.last_ok, f.status, f.error, f.next_fetch, f.failures, f.pending_redirect, f.nick_change, f.cert_change,
	f.pod_id, f.on_pod, f.archives`

func scanFeed(sc interface{ Scan(...any) error }, extra ...any) (*Feed, error) {
	var f Feed
	var meta string
	var lastFetch, lastOK, next int64
	dest := []any{&f.ID, &f.URL, &f.Kind, &f.Nick, &f.MetaNick, &f.HashURL, &meta, &f.ETag, &f.LastModified,
		&lastFetch, &lastOK, &f.Status, &f.Error, &next, &f.Failures, &f.PendingRedirect, &f.NickChange, &f.CertChange,
		&f.PodID, &f.OnPod, &f.Archives}
	if err := sc.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	var fields []twtxt.Field
	_ = json.Unmarshal([]byte(meta), &fields)
	f.Meta = twtxt.Metadata{Fields: fields}
	f.LastFetch, f.LastOK, f.NextFetch = fromUnix(lastFetch), fromUnix(lastOK), fromUnix(next)
	return &f, nil
}

// UpsertFeed ensures a feed row exists with the given kind and local nick.
// A feed never downgrades from follow/own to peek.
func (s *Store) UpsertFeed(url string, kind FeedKind, nick string) (*Feed, error) {
	_, err := s.db.Exec(`INSERT INTO feeds(url, kind, nick) VALUES (?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
			kind = CASE WHEN excluded.kind = 'peek' AND feeds.kind != 'peek' THEN feeds.kind ELSE excluded.kind END,
			nick = CASE WHEN excluded.nick != '' THEN excluded.nick ELSE feeds.nick END`, url, kind, nick)
	if err != nil {
		return nil, err
	}
	return s.FeedByURL(url)
}

// SetFeedKind changes a feed's kind (e.g. follow -> peek on unfollow).
func (s *Store) SetFeedKind(id int64, kind FeedKind) error {
	_, err := s.db.Exec(`UPDATE feeds SET kind = ? WHERE id = ?`, kind, id)
	return err
}

// SetFeedNick sets the local nick and clears a pending nick-change prompt.
func (s *Store) SetFeedNick(id int64, nick string) error {
	_, err := s.db.Exec(`UPDATE feeds SET nick = ?, nick_change = '', nick_ack = meta_nick WHERE id = ?`, nick, id)
	return err
}

// DismissNickChange records that the user declined the nick change.
func (s *Store) DismissNickChange(id int64) error {
	_, err := s.db.Exec(`UPDATE feeds SET nick_change = '', nick_ack = meta_nick WHERE id = ?`, id)
	return err
}

// ClearRedirect drops a pending redirect prompt.
func (s *Store) ClearRedirect(id int64) error {
	_, err := s.db.Exec(`UPDATE feeds SET pending_redirect = '' WHERE id = ?`, id)
	return err
}

// ChangeFeedURL moves a feed to a new URL (after the user accepted a
// redirect). If the new URL already exists, the old row is merged away.
func (s *Store) ChangeFeedURL(id int64, newURL string) error {
	if existing, err := s.FeedByURL(newURL); err == nil && existing.ID != id {
		_, err := s.db.Exec(`DELETE FROM feeds WHERE id = ?`, id)
		return err
	}
	_, err := s.db.Exec(`UPDATE feeds SET url = ?, pending_redirect = '', etag = '', last_modified = '', next_fetch = 0 WHERE id = ?`, newURL, id)
	return err
}

// DeleteFeed removes a feed and its twts.
func (s *Store) DeleteFeed(id int64) error {
	_, err := s.db.Exec(`DELETE FROM feeds WHERE id = ?`, id)
	return err
}

// FeedByURL returns a feed by its fetch URL.
func (s *Store) FeedByURL(url string) (*Feed, error) {
	return scanFeed(s.db.QueryRow(`SELECT `+feedCols+` FROM feeds f WHERE f.url = ?`, url))
}

// FeedByID returns a feed by ID.
func (s *Store) FeedByID(id int64) (*Feed, error) {
	return scanFeed(s.db.QueryRow(`SELECT `+feedCols+` FROM feeds f WHERE f.id = ?`, id))
}

// Feeds lists feeds of the given kinds with twt and unread counts.
func (s *Store) Feeds(kinds ...FeedKind) ([]*Feed, error) {
	q := `SELECT ` + feedCols + `,
		(SELECT COUNT(*) FROM twts t WHERE t.feed_id = f.id AND t.present = 1),
		(SELECT COALESCE(MAX(created), 0) FROM twts t WHERE t.feed_id = f.id),
		(SELECT COUNT(*) FROM twts t WHERE t.feed_id = f.id AND t.present = 1
			AND NOT EXISTS (SELECT 1 FROM read_state r WHERE r.hash = t.hash))
		FROM feeds f`
	var args []any
	if len(kinds) > 0 {
		q += ` WHERE f.kind IN (` + strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",") + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Feed
	for rows.Next() {
		var last int64
		var count, unread int
		f, err := scanFeed(rows, &count, &last, &unread)
		if err != nil {
			return nil, err
		}
		f.TwtCount, f.LastTwt, f.Unread = count, fromUnix(last), unread
		out = append(out, f)
	}
	return out, rows.Err()
}

// DueFeeds returns feeds of kinds whose next fetch time has passed.
func (s *Store) DueFeeds(now time.Time, kinds ...FeedKind) ([]*Feed, error) {
	all, err := s.Feeds(kinds...)
	if err != nil {
		return nil, err
	}
	var due []*Feed
	for _, f := range all {
		if !f.NextFetch.After(now) {
			due = append(due, f)
		}
	}
	return due, nil
}

// FetchState is the outcome of one fetch, recorded on the feed row.
type FetchState struct {
	Status          int
	Error           string
	ETag            string
	LastModified    string
	NextFetch       time.Time
	Failures        int
	PendingRedirect string
	CertChange      string // the Gemini server whose certificate changed
	OK              bool
}

// RecordFetch stores fetch metadata (without twt changes).
func (s *Store) RecordFetch(id int64, st FetchState) error {
	now := time.Now()
	_, err := s.db.Exec(`UPDATE feeds SET status = ?, error = ?, etag = CASE WHEN ? != '' THEN ? ELSE etag END,
		last_modified = CASE WHEN ? != '' THEN ? ELSE last_modified END, next_fetch = ?, failures = ?,
		pending_redirect = CASE WHEN ? != '' THEN ? ELSE pending_redirect END,
		cert_change = CASE WHEN ? THEN '' WHEN ? != '' THEN ? ELSE cert_change END,
		last_fetch = ?, last_ok = CASE WHEN ? THEN ? ELSE last_ok END WHERE id = ?`,
		st.Status, st.Error, st.ETag, st.ETag, st.LastModified, st.LastModified, unix(st.NextFetch), st.Failures,
		st.PendingRedirect, st.PendingRedirect, st.OK, st.CertChange, st.CertChange, unix(now), st.OK, unix(now), id)
	return err
}

// SetNextFetch sets when each of the feeds (by ID) is next due.
func (s *Store) SetNextFetch(next map[int64]time.Time) error {
	if len(next) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`UPDATE feeds SET next_fetch = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer st.Close()
	for id, t := range next {
		if _, err := st.Exec(unix(t), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ScheduleNow makes feeds due immediately (manual refresh).
func (s *Store) ScheduleNow(kinds ...FeedKind) error {
	q := `UPDATE feeds SET next_fetch = 0`
	var args []any
	if len(kinds) > 0 {
		q += ` WHERE kind IN (` + strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",") + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	_, err := s.db.Exec(q, args...)
	return err
}

// IncomingTwt is a parsed twt with its computed hash, ready to store.
type IncomingTwt struct {
	twtxt.Twt
	Hash        string
	HashVersion int
	Subject     string
	Mentions    []string // mentioned feed URLs (normalized)
}

// UpdateResult summarizes a feed content update.
type UpdateResult struct {
	New []int64 // IDs of newly seen twts
}

// ApplyFeed replaces the feed's metadata and twt set with a freshly parsed
// version. With archive set, twts are added from an archive feed: nothing is
// marked absent and they are flagged archived. Twts that left the feed are
// forgotten unless still needed (see purgeDead).
func (s *Store) ApplyFeed(ctx context.Context, feedID int64, meta twtxt.Metadata, hashURL string, twts []IncomingTwt, archive bool) (UpdateResult, error) {
	var res UpdateResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	if !archive {
		metaJSON, _ := json.Marshal(meta.Fields)
		metaNick := meta.Nick()
		// A nick change is flagged only when the feed's own nick changes
		// after one was seen (meta_nick is the previous value here), to
		// something you don't call it already and haven't declined. That
		// you follow a feed by another name than its nick isn't a change.
		// The prompt goes away if the feed takes your name for it.
		if _, err := tx.Exec(`UPDATE feeds SET meta = ?, hash_url = ?, meta_nick = ?,
			nick_change = CASE
				WHEN ? = nick THEN ''
				WHEN meta_nick != '' AND ? != meta_nick AND ? != '' AND nick != '' AND ? != nick_ack THEN ?
				ELSE nick_change END
			WHERE id = ?`, string(metaJSON), hashURL, metaNick, metaNick, metaNick, metaNick, metaNick, metaNick, feedID); err != nil {
			return res, err
		}
		if _, err := tx.Exec(`UPDATE twts SET present = 0 WHERE feed_id = ? AND archived = 0`, feedID); err != nil {
			return res, err
		}
	}
	ins, err := tx.Prepare(`INSERT OR IGNORE INTO twts(feed_id, hash, hash_version, created, ts_raw, text, subject, present, archived, first_seen)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`)
	if err != nil {
		return res, err
	}
	defer ins.Close()
	upd, err := tx.Prepare(`UPDATE twts SET present = 1 WHERE feed_id = ? AND hash = ?`)
	if err != nil {
		return res, err
	}
	defer upd.Close()
	// A twt already known from the feed is in this archive now; it's kept
	// like the twts the archive adds.
	arc, err := tx.Prepare(`UPDATE twts SET archived = 1, present = 1 WHERE feed_id = ? AND hash = ? AND archived = 0`)
	if err != nil {
		return res, err
	}
	defer arc.Close()
	men, err := tx.Prepare(`INSERT OR IGNORE INTO mentions(twt_id, target) VALUES (?, ?)`)
	if err != nil {
		return res, err
	}
	defer men.Close()

	now := unix(time.Now())
	for _, t := range twts {
		r, err := ins.Exec(feedID, t.Hash, t.HashVersion, t.Created.Unix(), t.TSRaw, t.Text, t.Subject, archive, now)
		if err != nil {
			return res, err
		}
		if n, _ := r.RowsAffected(); n == 1 {
			id, _ := r.LastInsertId()
			res.New = append(res.New, id)
			for _, m := range t.Mentions {
				if _, err := men.Exec(id, m); err != nil {
					return res, err
				}
			}
		} else if !archive {
			if _, err := upd.Exec(feedID, t.Hash); err != nil {
				return res, err
			}
		} else if _, err := arc.Exec(feedID, t.Hash); err != nil {
			return res, err
		}
	}
	if !archive {
		if _, err := tx.Exec(purgeDead); err != nil {
			return res, err
		}
	}
	return res, tx.Commit()
}

// purgeDead forgets twts that left their feed (deleted, or replaced by an
// edit) and aren't in an archive. One stays only while it's still needed:
// a live reply hangs off it, directly or through other such twts, so its
// conversation shows it as deleted, or you bookmarked it. The reply lookup
// repeats twts_subject's condition so it can use that partial index.
const purgeDead = `WITH RECURSIVE needed(hash) AS (
		SELECT d.hash FROM twts d WHERE d.present = 0 AND d.archived = 0
			AND EXISTS (SELECT 1 FROM twts r WHERE r.subject = d.hash AND r.subject != '' AND (r.present = 1 OR r.archived = 1))
		UNION
		SELECT d.hash FROM twts d JOIN twts r ON r.subject = d.hash JOIN needed n ON n.hash = r.hash
			WHERE d.present = 0 AND d.archived = 0
	)
	DELETE FROM twts WHERE present = 0 AND archived = 0
		AND hash NOT IN (SELECT hash FROM needed)
		AND hash NOT IN (SELECT hash FROM bookmarks)`

// MarkArchived records that twts of a feed moved out of it into one of its
// archives: they aren't gone, only no longer in the feed itself.
func (s *Store) MarkArchived(feedID int64, hashes ...string) error {
	if len(hashes) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`UPDATE twts SET archived = 1, present = 0 WHERE feed_id = ? AND hash = ?`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, h := range hashes {
		if _, err := st.Exec(feedID, h); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkAllRead marks the given twts read (by hash) without touching others.
func (s *Store) MarkRead(hashes ...string) error {
	if len(hashes) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`INSERT OR IGNORE INTO read_state(hash, at) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	now := unix(time.Now())
	for _, h := range hashes {
		if _, err := st.Exec(h, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkUnread clears the read state of a twt.
func (s *Store) MarkUnread(hash string) error {
	_, err := s.db.Exec(`DELETE FROM read_state WHERE hash = ?`, hash)
	return err
}

// MarkAllRead marks every present twt of the given kinds read.
func (s *Store) MarkAllRead(kinds ...FeedKind) error {
	if len(kinds) == 0 {
		kinds = []FeedKind{KindOwn, KindFollow, KindPeek}
	}
	q := `INSERT OR IGNORE INTO read_state(hash, at) SELECT t.hash, ? FROM twts t JOIN feeds f ON f.id = t.feed_id
		WHERE f.kind IN (` + strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",") + `)`
	args := []any{unix(time.Now())}
	for _, k := range kinds {
		args = append(args, k)
	}
	_, err := s.db.Exec(q, args...)
	return err
}

// SetBookmark bookmarks a twt, or takes its bookmark off.
func (s *Store) SetBookmark(hash string, on bool) error {
	q := `DELETE FROM bookmarks WHERE hash = ?1 AND ?2 > 0`
	if on {
		q = `INSERT OR IGNORE INTO bookmarks(hash, at) VALUES (?1, ?2)`
	}
	_, err := s.db.Exec(q, hash, unix(time.Now()))
	return err
}

// Mute kinds.
const (
	MuteFeed   = "feed"
	MuteThread = "thread"
)

// SetMute adds or removes a mute.
func (s *Store) SetMute(kind, value string, on bool) error {
	var err error
	if on {
		_, err = s.db.Exec(`INSERT OR IGNORE INTO mutes(kind, value) VALUES (?, ?)`, kind, value)
	} else {
		_, err = s.db.Exec(`DELETE FROM mutes WHERE kind = ? AND value = ?`, kind, value)
	}
	return err
}

// Mutes returns all mutes as kind -> set of values.
func (s *Store) Mutes() (map[string]map[string]bool, error) {
	rows, err := s.db.Query(`SELECT kind, value FROM mutes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if out[k] == nil {
			out[k] = map[string]bool{}
		}
		out[k][v] = true
	}
	return out, rows.Err()
}

// Get reads a kv value.
func (s *Store) Get(key string) string {
	var v string
	_ = s.db.QueryRow(`SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	return v
}

// Set writes a kv value.
func (s *Store) Set(key, value string) error {
	_, err := s.db.Exec(setKV, key, value)
	return err
}

const setKV = `INSERT INTO kv(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`

// ErrNotFound is returned when a lookup finds nothing.
var ErrNotFound = errors.New("not found")
