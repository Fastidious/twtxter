// Package pod talks to a twtxter-web pod (https://git.mills.io/fastidious/
// twtxter-web) as an app someone connected to their account there: it asks
// to be connected, copies what the account sees, sends what the person
// does, and hears of changes as they happen. The pod's internal/api
// documents the API; the types here are its JSON.
package pod

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"git.mills.io/fastidious/twtxter/twtxt"
)

// Client is a connection to a pod. Token is empty until it's connected.
type Client struct {
	URL   string // the pod's address, as Address gives it
	Token string
	ua    string
	http  *http.Client
}

// maxAnswer bounds what the pod may answer, and callTime how long it may
// take.
const (
	maxAnswer = 64 << 20
	callTime  = 60 * time.Second
)

// New is a client of the pod at address u.
func New(u, token, version string) *Client {
	return &Client{URL: strings.TrimRight(u, "/"), Token: token, ua: twtxt.AnonymousUserAgent(version), http: &http.Client{
		// A redirect means the pod lives elsewhere. Its new address is the
		// person's to enter: the token isn't sent there by itself.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Address reads a pod's address as people write it ("twtxter.com", or a
// link to one of its pages). It must be https, so the token never travels
// in the clear; http is only for a pod on this machine.
func Address(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("enter the pod's address, such as twtxter.com")
	}
	if !strings.Contains(s, "://") {
		scheme := "https://"
		if host, _, _ := strings.Cut(s, "/"); loopback(hostname(host)) {
			scheme = "http://"
		}
		s = scheme + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return "", errors.New("that doesn't look like a pod's address: try one like twtxter.com")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !loopback(u.Hostname()) {
			return "", errors.New("a pod's address starts with https://")
		}
	default:
		return "", errors.New("a pod's address starts with https://")
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), nil
}

func hostname(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Host names a pod by its address: "twtxter.com".
func Host(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}

// Host names the pod.
func (c *Client) Host() string { return Host(c.URL) }

// Error is what the pod answers when it won't do something.
type Error struct {
	Status        int
	Code          string // such as "app_disconnected"; "" when it isn't the pod's own answer
	Title, Detail string
	RetryAfter    time.Duration // 429 and 503: when to ask again
}

func (e *Error) Error() string {
	switch {
	case strings.HasPrefix(e.Detail, e.Title) && e.Detail != "":
		return e.Detail
	case e.Title != "" && e.Detail != "":
		return strings.TrimRight(e.Title, ".") + ". " + e.Detail
	case e.Title != "":
		return e.Title
	}
	return fmt.Sprintf("the pod answered %d %s", e.Status, http.StatusText(e.Status))
}

// Is reports whether err is the pod's answer with this code.
func Is(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// Unreachable is a request that got no answer, or only part of one.
type Unreachable struct{ Err error }

// Error says what went wrong at the bottom, such as "connection refused",
// without the addresses and calls around it.
func (e *Unreachable) Error() string {
	err := e.Err
	if errors.Is(err, context.DeadlineExceeded) {
		return "it took too long to answer"
	}
	for next := errors.Unwrap(err); next != nil; next = errors.Unwrap(err) {
		err = next
	}
	return err.Error()
}

func (e *Unreachable) Unwrap() error { return e.Err }

// Disconnected reports whether the pod no longer knows the token: the app
// was disconnected there, or the password changed.
func Disconnected(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusUnauthorized
}

// Refused reports whether the pod got the request and won't ever do it.
// Any other error may pass: no network, a pod restarting, too many
// requests.
func Refused(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status >= 400 && e.Status < 500 &&
		e.Status != http.StatusUnauthorized && e.Status != http.StatusRequestTimeout && e.Status != http.StatusTooManyRequests
}

func (c *Client) request(ctx context.Context, method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", c.ua)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, &Unreachable{err}
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	e := &Error{Status: res.StatusCode}
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
		e.RetryAfter = time.Duration(s) * time.Second
	}
	if to := res.Header.Get("Location"); res.StatusCode >= 300 && res.StatusCode < 400 {
		if u, err := res.Request.URL.Parse(to); err == nil && u.Host != "" {
			e.Title = c.Host() + " leads to " + u.Host + ". Connect to that address instead"
		}
		return nil, e
	}
	if strings.Contains(res.Header.Get("Content-Type"), "json") {
		var p struct{ Title, Detail, Code string }
		if json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&p) == nil {
			e.Code, e.Title, e.Detail = p.Code, p.Title, p.Detail
		}
	}
	return nil, e
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	res, err := c.request(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil || res.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return &Unreachable{err}
	}
	if err := json.Unmarshal(b, out); err != nil {
		return &Error{Status: res.StatusCode, Title: "the pod's answer makes no sense", Detail: err.Error()}
	}
	return nil
}

// Info is what a pod tells anyone about itself.
type Info struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Version string `json:"version"`
}

// Info asks whether there's a pod at the address: any other website gives
// an error. It needs no token.
func (c *Client) Info(ctx context.Context) (Info, error) {
	var out struct {
		Pod Info `json:"pod"`
	}
	if err := c.call(ctx, "GET", "/api/session", nil, &out); err != nil {
		return Info{}, err
	}
	if out.Pod.Version == "" || out.Pod.URL == "" {
		return Info{}, &Error{Status: http.StatusOK, Title: c.Host() + " isn't a twtxter-web pod"}
	}
	return out.Pod, nil
}

// Connecting.

// Code is what to show while waiting for approval: the link to open in a
// browser, and the code to compare with what it shows.
type Code struct {
	DeviceCode string `json:"deviceCode"`
	Code       string `json:"code"`
	URL        string `json:"url"`
	ExpiresAt  int64  `json:"expiresAt"`
	Interval   int    `json:"interval"`
}

// Connected is whose account the app was connected to.
type Connected struct {
	Pending bool   `json:"pending"`
	Token   string `json:"token"`
	Nick    string `json:"nick"`
	FeedURL string `json:"feedUrl"`
}

// Answers while connecting.
const (
	CodeDenied  = "connect_denied"
	CodeExpired = "connect_expired"
)

// Connect asks the pod to connect this app, which it names.
func (c *Client) Connect(ctx context.Context, name string) (Code, error) {
	var out Code
	err := c.call(ctx, "POST", "/api/connect", map[string]string{"name": name}, &out)
	var e *Error
	switch {
	case errors.As(err, &e) && (e.Status == http.StatusNotFound || e.Status == http.StatusMethodNotAllowed):
		return out, &Error{Status: e.Status, Title: c.Host() + " isn't a twtxter-web pod, or it's too old"}
	case errors.As(err, &e) && e.Status == http.StatusOK || err == nil && (out.DeviceCode == "" || out.Code == ""):
		return out, &Error{Status: http.StatusOK, Title: c.Host() + " isn't a twtxter-web pod"}
	case err != nil:
		return out, err
	}
	// The link is opened in a browser: only ever a web page.
	if u, err := url.Parse(out.URL); err != nil || u.Scheme != "https" && !loopback(u.Hostname()) {
		out.URL = c.URL + "/connect?code=" + url.QueryEscape(out.Code)
	}
	return out, nil
}

// Poll asks whether the request was approved.
func (c *Client) Poll(ctx context.Context, deviceCode string) (Connected, error) {
	var out Connected
	err := c.call(ctx, "POST", "/api/connect/poll", map[string]string{"deviceCode": deviceCode}, &out)
	return out, err
}

// Disconnect ends the connection: the token stops working.
func (c *Client) Disconnect(ctx context.Context) error {
	return c.call(ctx, "DELETE", "/api/apps/current", nil, nil)
}

// Reading.

// Sync is a page of what changed on the pod.
type Sync struct {
	Cursor  string   `json:"cursor"`
	More    bool     `json:"more"`
	Reset   bool     `json:"reset"`
	Twts    []Twt    `json:"twts"`
	Gone    []Gone   `json:"gone"`
	Feeds   []Feed   `json:"feeds"`
	Account *Account `json:"account"`
}

// Twt is a twt as its feed has it.
type Twt struct {
	FeedID      int64  `json:"feedId"`
	Hash        string `json:"hash"`
	HashVersion int    `json:"hashVersion"`
	TSRaw       string `json:"tsRaw"`
	Text        string `json:"text"`
	Archived    bool   `json:"archived"`
	Held        bool   `json:"held"`
}

// Gone is a twt no longer in its feed.
type Gone struct {
	FeedID int64  `json:"feedId"`
	Hash   string `json:"hash"`
}

// Feed is a feed the pod knows. ID is the pod's own number for it.
type Feed struct {
	ID          int64  `json:"id"`
	URL         string `json:"url"`
	HashURL     string `json:"hashUrl"`
	Nick        string `json:"nick"`
	Description string `json:"description"`
	Avatar      string `json:"avatar"`
	Kind        string `json:"kind"`
	Links       []Link `json:"links"`
	Following   int    `json:"following"`
	Archives    bool   `json:"archives"`
	Sub         string `json:"sub"` // own, follow or ""
	As          string `json:"as"`
	Local       bool   `json:"local"`
	Error       string `json:"error"`
}

// Link is one of a feed's links.
type Link struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Account is the person's side of things, whole: anything kept that isn't
// in it is no more. Feeds is nil while they're the same as at the last
// FeedsTag.
type Account struct {
	Feeds        []Feed   `json:"feeds"`
	FeedsTag     string   `json:"feedsTag"`
	Unread       []string `json:"unread"`
	Bookmarks    []string `json:"bookmarks"`
	MutedFeeds   []string `json:"mutedFeeds"`
	MutedThreads []string `json:"mutedThreads"`
	Filters      []Filter `json:"filters"`
	Hold         Hold     `json:"hold"`
}

// Filter hides or dims matching twts, as the config's.
type Filter struct {
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	Action string `json:"action"`
}

// Hold says whether new twts wait to be published, and until when (Unix
// milliseconds).
type Hold struct {
	Pending int   `json:"pending"`
	Until   int64 `json:"until"`
}

// Changes asks for a page of what changed since a cursor, "" for
// everything.
func (c *Client) Changes(ctx context.Context, since, feedsTag string) (*Sync, error) {
	out := &Sync{}
	q := url.Values{"since": {since}, "feeds": {feedsTag}}
	return out, c.call(ctx, "GET", "/api/sync?"+q.Encode(), nil, out)
}

// FeedPage asks for a page of one feed's twts after a cursor.
func (c *Client) FeedPage(ctx context.Context, feedID int64, since string) (*Sync, error) {
	out := &Sync{}
	q := url.Values{"feed": {strconv.FormatInt(feedID, 10)}, "since": {since}}
	return out, c.call(ctx, "GET", "/api/sync?"+q.Encode(), nil, out)
}

// MaxHashes is how many twts one request may name.
const MaxHashes = 500

// Twts asks for twts by hash or, with conversations, for all of the
// conversations they're in.
func (c *Client) Twts(ctx context.Context, hashes []string, conversations bool) (*Sync, error) {
	out := &Sync{}
	in := map[string]any{"hashes": hashes, "conversations": conversations}
	return out, c.call(ctx, "POST", "/api/twts/lookup", in, out)
}

// Lookup has the pod open a feed by its URL, fetching it if it must, and
// returns the pod's number for it.
func (c *Client) Lookup(ctx context.Context, feedURL string) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	err := c.call(ctx, "POST", "/api/feeds/lookup", map[string]string{"url": feedURL}, &out)
	return out.ID, err
}

// LoadArchive has the pod read the next of a feed's archives; more reports
// whether others remain.
func (c *Client) LoadArchive(ctx context.Context, feedID int64) (more bool, err error) {
	var out struct {
		More bool `json:"more"`
	}
	err = c.call(ctx, "POST", fmt.Sprintf("/api/feeds/%d/archive", feedID), nil, &out)
	return out.More, err
}

// Suggestion is a feed that people the account follows follow.
type Suggestion struct {
	Feed struct {
		ID   int64  `json:"id"`
		URL  string `json:"url"`
		Nick string `json:"nick"`
	} `json:"feed"`
	SharedBy []struct {
		Nick string `json:"nick"`
	} `json:"sharedBy"`
}

// Discover lists suggestions, the best first.
func (c *Client) Discover(ctx context.Context) ([]Suggestion, error) {
	var out []Suggestion
	return out, c.call(ctx, "GET", "/api/discover", nil, &out)
}

// Writing.

// Post writes a twt, the whole of it: a reply's "(#hash)" and mentions
// too.
func (c *Client) Post(ctx context.Context, text string) (hash string, err error) {
	var out struct {
		Hash string `json:"hash"`
	}
	err = c.call(ctx, "POST", "/api/twts", map[string]string{"text": text}, &out)
	return out.Hash, err
}

// Edit replaces all of a twt but the "(#hash)" it answers.
func (c *Client) Edit(ctx context.Context, hash, body string) (newHash string, err error) {
	var out struct {
		Hash string `json:"hash"`
	}
	err = c.call(ctx, "PATCH", "/api/twts/"+url.PathEscape(hash), map[string]any{"text": body, "whole": true}, &out)
	return out.Hash, err
}

// Delete removes a twt from the person's feed.
func (c *Client) Delete(ctx context.Context, hash string) error {
	return c.call(ctx, "DELETE", "/api/twts/"+url.PathEscape(hash), nil, nil)
}

// Release publishes held twts now.
func (c *Client) Release(ctx context.Context) error {
	return c.call(ctx, "POST", "/api/holds/release", struct{}{}, nil)
}

// Follow follows a feed as nick, or renames one followed already.
func (c *Client) Follow(ctx context.Context, feedURL, nick string) error {
	return c.call(ctx, "POST", "/api/follows", map[string]string{"url": feedURL, "nick": nick}, nil)
}

// Unfollow stops following the feed with this number.
func (c *Client) Unfollow(ctx context.Context, feedID int64) error {
	return c.call(ctx, "DELETE", fmt.Sprintf("/api/follows/%d", feedID), nil, nil)
}

// Profile is what a person says about their feed.
type Profile struct {
	Description   string `json:"description"`
	Links         []Link `json:"links"`
	FollowsPublic bool   `json:"followsPublic"`
	// StampClient: the pod names its software in their feed, in "# client".
	// nil on a pod that has no such setting.
	StampClient *bool `json:"stampClient,omitempty"`
}

// Profile reads the account's.
func (c *Client) Profile(ctx context.Context) (Profile, error) {
	var out Profile
	return out, c.call(ctx, "GET", "/api/me/profile", nil, &out)
}

// SetProfile saves the account's.
func (c *Client) SetProfile(ctx context.Context, p Profile) error {
	if p.Links == nil {
		p.Links = []Link{}
	}
	return c.call(ctx, "PUT", "/api/me/profile", p, nil)
}

// Marks.

// MarkRead marks twts read, or unread; at most MaxHashes.
func (c *Client) MarkRead(ctx context.Context, hashes []string, read bool) error {
	return c.call(ctx, "POST", "/api/read", map[string]any{"hashes": hashes, "unread": !read}, nil)
}

// Bookmark keeps a twt, or lets go of it.
func (c *Client) Bookmark(ctx context.Context, hash string, on bool) error {
	return c.call(ctx, onOff(on), "/api/twts/"+url.PathEscape(hash)+"/bookmark", nil, nil)
}

// MuteFeed mutes the feed with this number, or unmutes it.
func (c *Client) MuteFeed(ctx context.Context, feedID int64, on bool) error {
	return c.call(ctx, onOff(on), fmt.Sprintf("/api/mutes/%d", feedID), nil, nil)
}

// MuteThread mutes the conversation a twt is in, or unmutes it.
func (c *Client) MuteThread(ctx context.Context, hash string, on bool) error {
	return c.call(ctx, onOff(on), "/api/threads/"+url.PathEscape(hash)+"/mute", nil, nil)
}

func onOff(on bool) string {
	if on {
		return "PUT"
	}
	return "DELETE"
}
