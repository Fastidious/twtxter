// Package podtest is a pod to test against: it answers as twtxter-web
// does, from memory, for one account.
package podtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Token is the one the pod hands out, until Disconnect.
const Token = "test-token"

// Pod is a pod with one account, the feed numbered 1.
type Pod struct {
	*httptest.Server
	PageSize int // twts in a page of changes

	mu     sync.Mutex
	epoch  int
	token  string
	feeds  []*pod.Feed
	log    []change // what changed, oldest first; a twt once
	unread map[string]bool
	marks  map[string]map[string]bool // bookmark, mute-feed, mute-thread
	hold   pod.Hold
	filter []pod.Filter
	prof   pod.Profile
	arch   map[int64][][]string // texts of archives not loaded yet
	fail   func(r *http.Request) int
	lose   bool // take the next post, but don't answer
	calls  []string
	subs   map[chan string]bool
	sugg   []pod.Suggestion
	allow  bool
	files  map[string]string // feed files, by nick: see Serve
}

type change struct {
	seq  int
	twt  pod.Twt
	gone bool
}

// New starts a pod with nick's account.
func New(nick string) *Pod {
	p := &Pod{PageSize: 1000, epoch: 1, token: Token, unread: map[string]bool{}, arch: map[int64][][]string{}, subs: map[chan string]bool{}, files: map[string]string{},
		marks: map[string]map[string]bool{"bookmark": {}, "mute-feed": {}, "mute-thread": {}}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/connect", p.connect)
	mux.HandleFunc("POST /api/connect/poll", p.poll)
	mux.HandleFunc("GET /api/session", p.session)
	mux.HandleFunc("GET /{who}/twtxt.txt", p.file)
	for pattern, h := range map[string]http.HandlerFunc{
		"DELETE /api/apps/current":        p.disconnect,
		"GET /api/sync":                   p.sync,
		"POST /api/twts/lookup":           p.lookup,
		"POST /api/read":                  p.read,
		"PUT /api/twts/{key}/bookmark":    p.mark("bookmark"),
		"DELETE /api/twts/{key}/bookmark": p.mark("bookmark"),
		"PUT /api/mutes/{key}":            p.mark("mute-feed"),
		"DELETE /api/mutes/{key}":         p.mark("mute-feed"),
		"PUT /api/threads/{key}/mute":     p.mark("mute-thread"),
		"DELETE /api/threads/{key}/mute":  p.mark("mute-thread"),
		"POST /api/twts":                  p.post,
		"PATCH /api/twts/{hash}":          p.edit,
		"DELETE /api/twts/{hash}":         p.delete,
		"POST /api/holds/release":         p.release,
		"GET /api/me/profile":             p.profile,
		"PUT /api/me/profile":             p.profile,
		"POST /api/follows":               p.follow,
		"DELETE /api/follows/{id}":        p.unfollow,
		"POST /api/feeds/lookup":          p.open,
		"POST /api/feeds/{id}/archive":    p.archive,
		"GET /api/discover":               p.discover,
		"GET /api/events":                 p.events,
	} {
		mux.HandleFunc(pattern, p.authed(h))
	}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.calls = append(p.calls, r.Method+" "+r.URL.Path)
		fail := p.fail
		p.mu.Unlock()
		if fail != nil {
			if status := fail(r); status != 0 {
				problem(w, status, "test", "The test said no")
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
	p.AddFeed(pod.Feed{Nick: nick, Sub: "own", Local: true})
	return p
}

func problem(w http.ResponseWriter, status int, code, title string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"title": title, "code": code, "status": status})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// authed lets only the connected app through, and holds the pod still
// while h runs, but for the event stream.
func (p *Pod) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		ok := p.token != "" && r.Header.Get("Authorization") == "Bearer "+p.token
		if !ok {
			p.mu.Unlock()
			problem(w, http.StatusUnauthorized, "app_disconnected", "This app isn't connected any more")
			return
		}
		if r.URL.Path == "/api/events" {
			p.mu.Unlock()
			h(w, r)
			return
		}
		defer p.mu.Unlock()
		h(w, r)
	}
}

// session is what the pod tells anyone.
func (p *Pod) session(w http.ResponseWriter, r *http.Request) {
	answer(w, http.StatusOK, map[string]any{"pod": pod.Info{Name: "test", URL: p.URL, Version: "0.3.14"}, "setupNeeded": false})
}

// file is a feed file, at /~nick/twtxt.txt.
func (p *Pod) file(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	body, ok := p.files[strings.TrimPrefix(r.PathValue("who"), "~")]
	if !ok || !strings.HasPrefix(r.PathValue("who"), "~") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, body)
}

// What a test sets up, and looks at.

// Serve has the pod publish body as nick's feed file, "" for none, and
// returns where.
func (p *Pod) Serve(nick, body string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.files[nick] = body; body == "" {
		delete(p.files, nick)
	}
	return p.URL + "/~" + nick + "/twtxt.txt"
}

// AddFeed adds a feed, or changes the one at its URL, and returns its
// number. The URL is made from the nick when there's none.
func (p *Pod) AddFeed(f pod.Feed) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.URL == "" {
		f.URL = p.URL + "/~" + f.Nick + "/twtxt.txt"
	}
	if f.HashURL == "" {
		f.HashURL = f.URL
	}
	if f.Kind == "" {
		f.Kind = "person"
	}
	if f.Sub == "follow" && f.As == "" {
		f.As = f.Nick
	}
	for _, have := range p.feeds {
		if have.URL == f.URL {
			f.ID = have.ID
			*have = f
			p.tell("account")
			return f.ID
		}
	}
	f.ID = int64(len(p.feeds) + 1)
	p.feeds = append(p.feeds, &f)
	p.tell("account")
	return f.ID
}

// AddTwt adds a twt to a feed, unread unless the feed is the account's or
// isn't followed, and returns its hash.
func (p *Pod) AddTwt(feedID int64, at time.Time, text string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.add(feedID, at, text, false, false)
}

func (p *Pod) add(feedID int64, at time.Time, text string, archived, held bool) string {
	f := p.feeds[feedID-1]
	hash, v := twtxt.Hash(f.HashURL, at, text)
	if f.Sub == "follow" {
		p.unread[hash] = true
	}
	p.change(pod.Twt{FeedID: feedID, Hash: hash, HashVersion: v, TSRaw: twtxt.FormatTimestamp(at), Text: text, Archived: archived, Held: held}, false)
	p.tell("twts.new")
	return hash
}

func (p *Pod) change(t pod.Twt, gone bool) {
	seq := 1
	if n := len(p.log); n > 0 {
		seq = p.log[n-1].seq + 1
	}
	p.log = slices.DeleteFunc(p.log, func(c change) bool { return c.twt.FeedID == t.FeedID && c.twt.Hash == t.Hash })
	p.log = append(p.log, change{seq, t, gone})
}

// RemoveTwt takes a twt out of its feed.
func (p *Pod) RemoveTwt(hash string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.remove(hash)
}

func (p *Pod) remove(hash string) bool {
	c := p.find(hash)
	if c == nil {
		return false
	}
	p.change(c.twt, true)
	p.tell("twt.deleted")
	return true
}

func (p *Pod) find(hash string) *change {
	for i, c := range p.log {
		if c.twt.Hash == hash && !c.gone {
			return &p.log[i]
		}
	}
	return nil
}

// AddArchive gives a feed an archive that the pod hasn't loaded.
func (p *Pod) AddArchive(feedID int64, texts ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.arch[feedID] = append(p.arch[feedID], texts)
	p.feeds[feedID-1].Archives = true
}

// SetUnread marks a twt as read or not, as the web would.
func (p *Pod) SetUnread(hash string, unread bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if unread {
		p.unread[hash] = true
	} else {
		delete(p.unread, hash)
	}
	p.tell("read")
}

// Unread reports whether the pod has a twt as unread.
func (p *Pod) Unread(hash string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unread[hash]
}

// SetMark sets or clears a mark on the pod: kind is bookmark, mute-feed
// (key: its number) or mute-thread.
func (p *Pod) SetMark(kind, key string, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on {
		p.marks[kind][key] = true
	} else {
		delete(p.marks[kind], key)
	}
	p.tell("account")
}

// Marked reports whether the pod has a mark.
func (p *Pod) Marked(kind, key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.marks[kind][key]
}

// SetFilters sets the account's filters.
func (p *Pod) SetFilters(f ...pod.Filter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.filter = f
}

// Suggest sets what the pod suggests following.
func (p *Pod) Suggest(nick, url string, by ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var s pod.Suggestion
	s.Feed.Nick, s.Feed.URL = nick, url
	for _, n := range by {
		s.SharedBy = append(s.SharedBy, struct {
			Nick string `json:"nick"`
		}{n})
	}
	p.sugg = append(p.sugg, s)
}

// HoldUntil makes the pod hold back new twts until t.
func (p *Pod) HoldUntil(t time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hold.Until = t.UnixMilli()
}

// Fail has the pod answer requests with the status f returns, 0 for as
// usual; nil ends it.
func (p *Pod) Fail(f func(r *http.Request) int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = f
}

// LoseAnswer has the pod take the next twt without ever saying so.
func (p *Pod) LoseAnswer() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lose = true
}

// Restore makes the pod's database another one: cursors mean nothing now.
func (p *Pod) Restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.epoch++
}

// Revoke disconnects the app, as someone would on the web.
func (p *Pod) Revoke() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.token = ""
	p.tell("")
}

// Approve has the next poll find the request approved.
func (p *Pod) Approve() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.allow = true
}

// Calls lists the requests made so far ("GET /api/sync"), and forgets
// them.
func (p *Pod) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.calls
	p.calls = nil
	return out
}

// Texts are the current twts of a feed, oldest first.
func (p *Pod) Texts(feedID int64) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, c := range p.log {
		if c.twt.FeedID == feedID && !c.gone {
			out = append(out, c.twt.Text)
		}
	}
	return out
}

// Feed is what the pod knows of a feed.
func (p *Pod) Feed(id int64) pod.Feed {
	p.mu.Lock()
	defer p.mu.Unlock()
	return *p.feeds[id-1]
}

// SavedProfile is the account's profile.
func (p *Pod) SavedProfile() pod.Profile {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.prof
}

// StampsClient gives the account the "# client" setting, which older pods
// don't have.
func (p *Pod) StampsClient(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prof.StampClient = &on
}

// Streams is how many event streams are open.
func (p *Pod) Streams() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.subs)
}

// tell sends an event to the open streams (mu held); "" closes them.
func (p *Pod) tell(event string) {
	for ch := range p.subs {
		select {
		case ch <- event:
		default:
		}
	}
}

// The API.

func (p *Pod) connect(w http.ResponseWriter, r *http.Request) {
	answer(w, http.StatusCreated, pod.Code{DeviceCode: "device", Code: "WXYZ-2345", URL: p.URL + "/connect#code=WXYZ-2345",
		ExpiresAt: time.Now().Add(10 * time.Minute).UnixMilli(), Interval: 1})
}

func (p *Pod) poll(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.allow {
		answer(w, 200, pod.Connected{Pending: true})
		return
	}
	p.token = Token
	answer(w, 200, pod.Connected{Token: p.token, Nick: p.feeds[0].Nick, FeedURL: p.feeds[0].URL})
}

func (p *Pod) disconnect(w http.ResponseWriter, r *http.Request) {
	p.token = ""
	p.tell("")
	w.WriteHeader(http.StatusNoContent)
}

func (p *Pod) sync(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	after := 0
	if since := q.Get("since"); since != "" {
		epoch, seq, _ := strings.Cut(since, ".")
		if epoch != strconv.Itoa(p.epoch) {
			answer(w, 200, pod.Sync{Reset: true})
			return
		}
		after, _ = strconv.Atoi(seq)
	}
	only, _ := strconv.ParseInt(q.Get("feed"), 10, 64)
	out := pod.Sync{}
	last := after
	for _, c := range p.log {
		f := p.feeds[c.twt.FeedID-1]
		if c.seq <= after || only != 0 && f.ID != only || only == 0 && f.Sub == "" && !f.Local {
			continue
		}
		if len(out.Twts)+len(out.Gone) == p.PageSize {
			out.More = true
			break
		}
		last = c.seq
		if c.gone {
			out.Gone = append(out.Gone, pod.Gone{FeedID: f.ID, Hash: c.twt.Hash})
		} else {
			out.Twts = append(out.Twts, c.twt)
		}
	}
	out.Cursor = fmt.Sprintf("%d.%d", p.epoch, last)
	out.Feeds = p.feedsOf(out.Twts)
	if only != 0 {
		if !slices.ContainsFunc(out.Feeds, func(f pod.Feed) bool { return f.ID == only }) {
			out.Feeds = append(out.Feeds, *p.feeds[only-1])
		}
	} else if !out.More {
		out.Account = p.account(q.Get("feeds"))
	}
	answer(w, 200, out)
}

func (p *Pod) feedsOf(ts []pod.Twt) []pod.Feed {
	var out []pod.Feed
	seen := map[int64]bool{}
	for _, t := range ts {
		if !seen[t.FeedID] {
			seen[t.FeedID] = true
			out = append(out, *p.feeds[t.FeedID-1])
		}
	}
	return out
}

func (p *Pod) account(tag string) *pod.Account {
	acc := &pod.Account{Filters: p.filter, Hold: pod.Hold{}}
	feeds := []pod.Feed{}
	for _, f := range p.feeds {
		if f.Sub != "" || f.Local {
			feeds = append(feeds, *f)
		}
	}
	b, _ := json.Marshal(feeds)
	if acc.FeedsTag, _ = twtxt.Hash("", time.Unix(0, 0), string(b)); acc.FeedsTag != tag {
		acc.Feeds = feeds
	}
	for h := range p.unread {
		acc.Unread = append(acc.Unread, h)
	}
	for h := range p.marks["bookmark"] {
		acc.Bookmarks = append(acc.Bookmarks, h)
	}
	for h := range p.marks["mute-thread"] {
		acc.MutedThreads = append(acc.MutedThreads, h)
	}
	for id := range p.marks["mute-feed"] {
		n, _ := strconv.Atoi(id)
		acc.MutedFeeds = append(acc.MutedFeeds, p.feeds[n-1].URL)
	}
	for _, c := range p.log {
		if c.twt.Held && !c.gone {
			acc.Hold.Pending++
			acc.Hold.Until = p.hold.Until
		}
	}
	return acc
}

func body[T any](r *http.Request) (v T) {
	_ = json.NewDecoder(r.Body).Decode(&v)
	return v
}

func (p *Pod) lookup(w http.ResponseWriter, r *http.Request) {
	in := body[struct {
		Hashes        []string
		Conversations bool
	}](r)
	var out pod.Sync
	for _, c := range p.log {
		sub := twtxt.SubjectOf(c.twt.Text)
		if !c.gone && (slices.Contains(in.Hashes, c.twt.Hash) || in.Conversations && sub != nil && slices.Contains(in.Hashes, sub.Hash)) {
			out.Twts = append(out.Twts, c.twt)
		}
	}
	out.Feeds = p.feedsOf(out.Twts)
	answer(w, 200, out)
}

func (p *Pod) read(w http.ResponseWriter, r *http.Request) {
	in := body[struct {
		Hashes []string
		Unread bool
	}](r)
	for _, h := range in.Hashes {
		if in.Unread {
			p.unread[h] = true
		} else {
			delete(p.unread, h)
		}
	}
	p.tell("read")
	w.WriteHeader(http.StatusNoContent)
}

func (p *Pod) mark(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if key := r.PathValue("key"); r.Method == "PUT" {
			p.marks[kind][key] = true
		} else {
			delete(p.marks[kind], key)
		}
		p.tell("account")
		w.WriteHeader(http.StatusNoContent)
	}
}

func (p *Pod) post(w http.ResponseWriter, r *http.Request) {
	in := body[struct{ Text string }](r)
	if strings.Contains(in.Text, "refuse me") {
		problem(w, http.StatusUnprocessableEntity, "refused", "That can't be posted")
		return
	}
	hash := p.add(1, time.Now(), in.Text, false, p.hold.Until > time.Now().UnixMilli())
	if p.lose {
		p.lose = false
		panic(http.ErrAbortHandler)
	}
	answer(w, http.StatusCreated, map[string]string{"hash": hash})
}

func (p *Pod) edit(w http.ResponseWriter, r *http.Request) {
	in := body[struct {
		Text  string
		Whole bool
	}](r)
	c := p.find(r.PathValue("hash"))
	if c == nil || c.twt.FeedID != 1 {
		problem(w, http.StatusNotFound, "not_found", "There's no such twt")
		return
	}
	was := c.twt
	at, _ := twtxt.ParseTimestamp(was.TSRaw)
	subject, _ := twtxt.SplitEdit(was.Text)
	p.change(was, true)
	answer(w, 200, map[string]string{"hash": p.add(1, at, twtxt.JoinEdit(subject, in.Text), false, was.Held)})
}

func (p *Pod) delete(w http.ResponseWriter, r *http.Request) {
	if !p.remove(r.PathValue("hash")) {
		problem(w, http.StatusNotFound, "not_found", "There's no such twt")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *Pod) release(w http.ResponseWriter, r *http.Request) {
	for _, c := range slices.Clone(p.log) {
		if c.twt.Held && !c.gone {
			c.twt.Held = false
			p.change(c.twt, false)
		}
	}
	p.tell("hold")
	w.WriteHeader(http.StatusNoContent)
}

func (p *Pod) profile(w http.ResponseWriter, r *http.Request) {
	if r.Method == "PUT" {
		in := body[pod.Profile](r)
		if in.StampClient == nil || p.prof.StampClient == nil {
			in.StampClient = p.prof.StampClient
		}
		p.prof = in
		p.feeds[0].Description, p.feeds[0].Links = p.prof.Description, p.prof.Links
	}
	answer(w, 200, p.prof)
}

func (p *Pod) follow(w http.ResponseWriter, r *http.Request) {
	in := body[struct{ URL, Nick string }](r)
	for _, f := range p.feeds {
		if f.URL == in.URL {
			f.Sub, f.As = "follow", in.Nick
			answer(w, 200, f)
			return
		}
	}
	f := &pod.Feed{ID: int64(len(p.feeds) + 1), URL: in.URL, HashURL: in.URL, Nick: in.Nick, Kind: "person", Sub: "follow", As: in.Nick}
	p.feeds = append(p.feeds, f)
	answer(w, http.StatusCreated, f)
}

func (p *Pod) unfollow(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	p.feeds[id-1].Sub, p.feeds[id-1].As = "", ""
	w.WriteHeader(http.StatusNoContent)
}

func (p *Pod) open(w http.ResponseWriter, r *http.Request) {
	in := body[struct{ URL string }](r)
	for _, f := range p.feeds {
		if f.URL == in.URL {
			answer(w, 200, f)
			return
		}
	}
	problem(w, http.StatusUnprocessableEntity, "not_a_feed", "There's no feed at that address")
}

func (p *Pod) archive(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	left := p.arch[id]
	if len(left) == 0 {
		answer(w, 200, map[string]any{"added": 0, "more": false})
		return
	}
	for i, text := range left[0] {
		p.add(id, time.Date(2025, 1, 1, i, 0, 0, 0, time.UTC), text, true, false)
	}
	p.arch[id] = left[1:]
	answer(w, 200, map[string]any{"added": len(left[0]), "more": len(left) > 1})
}

func (p *Pod) discover(w http.ResponseWriter, r *http.Request) { answer(w, 200, p.sugg) }

func (p *Pod) events(w http.ResponseWriter, r *http.Request) {
	ch := make(chan string, 64)
	p.mu.Lock()
	p.subs[ch] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.subs, ch)
		p.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(event string) {
		fmt.Fprintf(w, "event: %s\ndata: {}\n\n", event)
		w.(http.Flusher).Flush()
	}
	send("counts")
	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-ch:
			if event == "" {
				return
			}
			send(event)
		}
	}
}
