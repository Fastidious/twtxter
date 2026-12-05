package twtxt

import (
	"fmt"
	"regexp"
)

// ClientName is the product token twtxter sends.
const ClientName = "twtxter"

// FollowerUserAgent is the single-follower User-Agent from twtxt v1
// discoverability and https://twtxt.dev/exts/multiuser-user-agent.html:
//
//	twtxter/1.0.0 (+https://example.com/twtxt.txt; @nick)
//
// It lets a feed's owner find their followers in their access logs.
func FollowerUserAgent(version, feedURL, nick string) string {
	if feedURL == "" {
		return AnonymousUserAgent(version)
	}
	if nick == "" {
		return fmt.Sprintf("%s/%s (+%s)", ClientName, version, feedURL)
	}
	return fmt.Sprintf("%s/%s (+%s; @%s)", ClientName, version, feedURL, nick)
}

// AnonymousUserAgent is sent when fetching feeds the user does not follow
// (discovery "peeks"), so the user does not appear as their follower.
func AnonymousUserAgent(version string) string {
	return ClientID(version)
}

// ClientID names this client and its version, "twtxter/0.3.0": the product
// token of the User-Agent and the value of your feed's "# client" field.
func ClientID(version string) string {
	return ClientName + "/" + version
}

// UserAgentInfo is what a twtxt User-Agent reveals about its sender.
type UserAgentInfo struct {
	Client    string
	Version   string
	URL       string // single follower: their feed URL
	Nick      string // single follower: their nick
	WhoFollow string // multi-user client: the "who follows" resource
	Contact   string // multi-user client: optional contact
}

var (
	uaSingle = regexp.MustCompile(`^([^/\s]+)/(\S+)\s+\(\+(\S+?);\s*@(\S+?)\)`)
	uaMulti  = regexp.MustCompile(`^([^/\s]+)/(\S+)\s+\(~(\S+?)(?:;\s*contact=(\S+?))?\)`)
)

// ParseUserAgent recognizes both twtxt follower User-Agent forms.
func ParseUserAgent(ua string) (UserAgentInfo, bool) {
	if m := uaSingle.FindStringSubmatch(ua); m != nil {
		return UserAgentInfo{Client: m[1], Version: m[2], URL: m[3], Nick: m[4]}, true
	}
	if m := uaMulti.FindStringSubmatch(ua); m != nil {
		return UserAgentInfo{Client: m[1], Version: m[2], WhoFollow: m[3], Contact: m[4]}, true
	}
	return UserAgentInfo{}, false
}
