package twtxt

import (
	"encoding/base32"
	"time"

	"golang.org/x/crypto/blake2b"
)

// Twt Hash parameters, from https://twtxt.dev/exts/twt-hash.html and
// https://twtxt.dev/exts/twt-hash-v2.html.
const (
	HashV1Length = 7
	HashV2Length = 12
)

// HashV2Epoch is the instant from which twts are hashed with Twt Hash v2.
// Twts created before it keep their v1 hash forever.
var HashV2Epoch = time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)

var hashEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// HashVersion returns the Twt Hash version that applies to a twt created at t.
func HashVersion(t time.Time) int {
	if t.Before(HashV2Epoch) {
		return 1
	}
	return 2
}

// Hash computes the Twt Hash of a twt, choosing v1 or v2 by its timestamp.
//
// hashURL is the first "# url" metadata value of the (main) feed, or the URL
// the feed was fetched from when it has none. text is the raw twt text: the
// bytes after the first TAB, U+2028 separators included, not trimmed.
func Hash(hashURL string, created time.Time, text string) (hash string, version int) {
	version = HashVersion(created)
	return HashWithVersion(version, hashURL, created, text), version
}

// HashWithVersion computes the Twt Hash using an explicit hash version.
func HashWithVersion(version int, hashURL string, created time.Time, text string) string {
	payload := hashURL + "\n" + NormalizeTimestamp(created) + "\n" + text
	sum := blake2b.Sum256([]byte(payload))
	enc := hashEncoding.EncodeToString(sum[:])
	if version >= 2 {
		return enc[:HashV2Length]
	}
	return enc[len(enc)-HashV1Length:]
}
