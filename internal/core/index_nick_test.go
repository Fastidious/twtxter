package core

import (
	"context"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

func nickIndex(feeds ...*store.Feed) *Index {
	ix := &Index{Feeds: map[int64]*store.Feed{}, FeedByURL: map[string]*store.Feed{},
		group: map[string]int{}, byNick: map[string][]int{}}
	for i, f := range feeds {
		f.ID = int64(i + 1)
	}
	ix.indexFeeds(feeds)
	return ix
}

func urlsMeta(urls ...string) twtxt.Metadata {
	var m twtxt.Metadata
	for _, u := range urls {
		m.Add("url", u)
	}
	return m
}

func TestSameNick(t *testing.T) {
	ix := nickIndex(
		&store.Feed{URL: "https://xuu.example/twtxt.txt", Nick: "xuu", Kind: store.KindFollow},
		&store.Feed{URL: "https://twtxt.net/user/xuu/twtxt.txt", MetaNick: "XUU", Kind: store.KindPeek},
		&store.Feed{URL: "https://movq.de/twtxt.txt", Nick: "movq", Kind: store.KindFollow},
	)
	if got := ix.SameNick("xuu", "https://xuu.example/twtxt.txt"); len(got) != 1 || got[0] != "https://twtxt.net/user/xuu/twtxt.txt" {
		t.Errorf("SameNick(xuu) = %v", got)
	}
	if got := ix.SameNick("movq", "https://movq.de/twtxt.txt"); len(got) != 0 {
		t.Errorf("movq is unique, got %v", got)
	}
}

// Copies of one feed under its other URLs (http and https, a raw mirror)
// don't make its nick ambiguous; a different feed with the nick does.
func TestSameNickIgnoresCopies(t *testing.T) {
	eric := "https://eric.example/twtxt.txt"
	ericHTTP := "http://eric.example/twtxt.txt"
	gabe := "https://gabe.example/twtxt.txt"
	gabeRaw := "https://raw.example/gabe/main/twtxt.txt"
	ix := nickIndex(
		&store.Feed{URL: eric, Nick: "eric", Kind: store.KindFollow, HashURL: ericHTTP, Meta: urlsMeta(ericHTTP, eric)},
		&store.Feed{URL: ericHTTP, MetaNick: "eric", Kind: store.KindPeek, HashURL: ericHTTP, Meta: urlsMeta(ericHTTP, eric)},
		&store.Feed{URL: gabe, Nick: "Gabe", Kind: store.KindFollow, Meta: urlsMeta(gabe)},
		&store.Feed{URL: gabeRaw, MetaNick: "Gabe", Kind: store.KindPeek, HashURL: gabe, Meta: urlsMeta(gabe)},
		&store.Feed{URL: "https://pod.example/user/gabe/twtxt.txt", MetaNick: "gabe", Kind: store.KindPeek},
	)
	if got := ix.SameNick("eric", eric); len(got) != 0 {
		t.Errorf("eric's http copy counted as another eric: %v", got)
	}
	if got := ix.SameNick("eric", ericHTTP); len(got) != 0 {
		t.Errorf("SameNick from the http copy: %v", got)
	}
	if got := ix.SameNick("Gabe", gabe); len(got) != 1 || got[0] != "https://pod.example/user/gabe/twtxt.txt" {
		t.Errorf("SameNick(Gabe) = %v, want only the pod feed", got)
	}
	if got := ix.SameNick("gabe", "https://pod.example/user/gabe/twtxt.txt"); len(got) != 1 || got[0] != gabe {
		t.Errorf("SameNick from the pod feed = %v, want the followed feed once", got)
	}
	// The followed feed stands in for its copies; a different feed with the
	// nick stands for itself.
	for i, want := range []bool{true, false, true, false, true} {
		if f := ix.Feeds[int64(i+1)]; ix.IsMain(f) != want {
			t.Errorf("IsMain(%s) = %v, want %v", f.URL, !want, want)
		}
	}
	// A URL only metadata names resolves to the followed feed.
	ix = nickIndex(&store.Feed{URL: eric, Nick: "eric", Kind: store.KindFollow, Meta: urlsMeta(ericHTTP, eric)})
	if f := ix.FeedByURL[ericHTTP]; f == nil || f.URL != eric {
		t.Errorf("FeedByURL[http alias] = %v", f)
	}
}

// Discovery and gap-filling peeks use a followed feed for any URL it names
// as its own, and copies peeked before are removed.
func TestPeeksUseFollowedFeedAliases(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	eric := fx.url("/eric.txt")
	alias := "http://eric.example/twtxt.txt"
	recent := twtxt.FormatTimestamp(time.Now().Add(-time.Hour).UTC())
	fx.serve("/eric.txt", "# nick = eric\n# url = "+alias+"\n# url = "+eric+"\n\n"+recent+"\tHello @<eric "+alias+">\n")
	if _, err := fx.svc.Follow(ctx, "eric", eric); err != nil {
		t.Fatal(err)
	}
	fx.sync(false)
	// A copy left over from before aliases were recognized.
	if _, err := fx.svc.Store.UpsertFeed(alias, store.KindPeek, ""); err != nil {
		t.Fatal(err)
	}
	if err := fx.svc.discoverPeeks(); err != nil {
		t.Fatal(err)
	}
	if f, _ := fx.svc.Store.FeedByURL(alias); f != nil {
		t.Errorf("peeked copy at %s not removed (or re-created by discovery)", alias)
	}
	f, err := fx.svc.PeekNow(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	if f == nil || f.URL != eric {
		t.Errorf("PeekNow(alias) = %v, want the followed feed", f)
	}
	if f, _ := fx.svc.Store.FeedByURL(alias); f != nil {
		t.Errorf("PeekNow created a copy at %s", alias)
	}
}

// SameNickFollowed only counts feeds you follow: your own feed and peeked
// feeds sharing the nick don't make it ambiguous.
func TestSameNickFollowed(t *testing.T) {
	ix := nickIndex(
		&store.Feed{URL: "https://me.example/twtxt.txt", Nick: "david", Kind: store.KindOwn},
		&store.Feed{URL: "https://alt.example/twtxt.txt", Nick: "david", Kind: store.KindFollow},
		&store.Feed{URL: "https://pod.example/user/bender/twtxt.txt", MetaNick: "bender", Kind: store.KindPeek},
		&store.Feed{URL: "https://twtxt.net/user/bender/twtxt.txt", Nick: "bender", Kind: store.KindFollow},
		&store.Feed{URL: "https://a.example/twtxt.txt", Nick: "xuu", Kind: store.KindFollow},
		&store.Feed{URL: "https://b.example/twtxt.txt", Nick: "xuu", Kind: store.KindFollow},
	)
	for _, c := range []struct {
		nick, url string
		want      int
	}{
		{"david", "https://alt.example/twtxt.txt", 0},
		{"bender", "https://twtxt.net/user/bender/twtxt.txt", 0},
		{"xuu", "https://a.example/twtxt.txt", 1},
	} {
		if got := ix.SameNickFollowed(c.nick, c.url); len(got) != c.want {
			t.Errorf("SameNickFollowed(%s) = %v, want %d", c.nick, got, c.want)
		}
	}
	if got := ix.SameNick("bender", "https://twtxt.net/user/bender/twtxt.txt"); len(got) != 1 {
		t.Errorf("SameNick(bender) = %v: elsewhere peeked feeds still count", got)
	}
}
