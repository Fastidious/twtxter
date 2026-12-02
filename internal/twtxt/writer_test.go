package twtxt

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const ownFeed = `# My twtxt feed
# nick = me
# url = https://me.example/twtxt.txt
# follow = joe https://joe.example/twtxt.txt
# following = 1
# a custom comment

2024-01-01T10:00:00+01:00	first
2024-01-02T10:00:00+01:00	second
`

func TestFeedFileFollows(t *testing.T) {
	f := LoadFeedFile([]byte(ownFeed))
	if f.AddFollow("joe2", "HTTPS://JOE.example/twtxt.txt/") {
		t.Errorf("duplicate follow accepted")
	}
	if !f.AddFollow("ann", "https://ann.example/twtxt.txt") {
		t.Fatalf("follow rejected")
	}
	got := string(f.Bytes())
	want := `# My twtxt feed
# nick = me
# url = https://me.example/twtxt.txt
# follow = joe https://joe.example/twtxt.txt
# follow = ann https://ann.example/twtxt.txt
# following = 2
# a custom comment

2024-01-01T10:00:00+01:00	first
2024-01-02T10:00:00+01:00	second
`
	if got != want {
		t.Errorf("after follow:\n%s", got)
	}
	if !f.RemoveFollow("https://joe.example/twtxt.txt") {
		t.Fatalf("unfollow failed")
	}
	if strings.Contains(string(f.Bytes()), "joe") || !strings.Contains(string(f.Bytes()), "# following = 1") {
		t.Errorf("after unfollow:\n%s", f.Bytes())
	}
	if !f.RenameFollow("https://ann.example/twtxt.txt", "annie") || f.Follows()[0].Nick != "annie" {
		t.Errorf("rename failed: %v", f.Follows())
	}
}

func TestFeedFileFieldsAndTwts(t *testing.T) {
	f := LoadFeedFile([]byte(ownFeed))
	f.SetField("description", "Hello\nthere")
	f.SetField("nick", "myself")
	f.SetField("url", "https://me.example/twtxt.txt", "gemini://me.example/twtxt.txt")
	feed := f.Parse()
	if feed.Meta.Nick() != "myself" || len(feed.Meta.URLs()) != 2 || feed.Meta.Description() != "Hello\u2028there" {
		t.Errorf("meta = %+v", feed.Meta)
	}
	now := time.Date(2024, 2, 1, 12, 0, 0, 0, time.FixedZone("", -5*3600))
	tw := f.AppendTwt(now, SanitizeText("multi\nline\ttext\x07"))
	if tw.Text != "multi\u2028line text" {
		t.Errorf("sanitized = %q", tw.Text)
	}
	if !strings.HasSuffix(string(f.Bytes()), "2024-02-01T12:00:00-05:00\tmulti\u2028line text\n") {
		t.Errorf("appended:\n%s", f.Bytes())
	}
	hashURL := f.Parse().HashURL("")
	h, _ := Hash(hashURL, tw.Created, tw.Text)
	i, found, ok := f.FindTwt(hashURL, h)
	if !ok || found.Text != tw.Text {
		t.Fatalf("FindTwt failed")
	}
	edited, _ := f.ReplaceTwt(i, "edited", true, time.Now())
	if edited.TSRaw != "2024-02-01T12:00:00-05:00" {
		t.Errorf("timestamp not kept: %s", edited.TSRaw)
	}
	f.DeleteLine(i)
	if len(f.Parse().Twts) != 2 {
		t.Errorf("delete failed")
	}
}

func TestAppendToEmptyAndMetadataOnly(t *testing.T) {
	f := LoadFeedFile(nil)
	f.SetField("nick", "me")
	f.AppendTwt(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), "hi")
	if got := string(f.Bytes()); got != "# nick = me\n\n2024-01-01T00:00:00Z\thi\n" {
		t.Errorf("got %q", got)
	}
}

func TestRotate(t *testing.T) {
	const hashURL = "https://me.example/twtxt.txt"
	f := LoadFeedFile([]byte("# nick = me\n# url = https://me.example/twtxt.txt\n# prev = aaaaaaa twtxt-old.txt\n"))
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		f.AppendTwt(base.Add(time.Duration(i)*time.Hour), fmt.Sprintf("twt %d", i))
	}
	if f.PlanArchive(20, 3, hashURL) != nil {
		t.Fatalf("rotated below threshold")
	}
	before := len(f.Lines)
	arc := f.PlanArchive(8, 3, hashURL)
	if arc == nil {
		t.Fatalf("no rotation")
	}
	if len(f.Lines) != before {
		t.Fatalf("planning changed the feed")
	}
	a := arc.Parse()
	if len(a.Twts) != 7 || a.Twts[0].Text != "twt 0" || a.Twts[6].Text != "twt 6" {
		t.Fatalf("archive twts = %+v", a.Twts)
	}
	if a.Meta.Get("prev") != "aaaaaaa twtxt-old.txt" || a.HashURL("") != hashURL {
		t.Errorf("archive meta = %+v", a.Meta)
	}

	// A twt posted while the archive was being published stays.
	f.AppendTwt(base.Add(20*time.Hour), "twt 20")
	if n := f.TrimArchived(arc, hashURL, "twtxt-2025-01-01.txt"); n != 7 {
		t.Errorf("trimmed %d twts, want 7", n)
	}
	main := f.Parse()
	var kept []string
	for _, tw := range main.Twts {
		kept = append(kept, tw.Text)
	}
	if strings.Join(kept, ",") != "twt 7,twt 8,twt 9,twt 20" {
		t.Errorf("main keeps %v", kept)
	}
	last := a.Twts[len(a.Twts)-1]
	h, _ := Hash(hashURL, last.Created, last.Text)
	p, ok := main.Meta.Prev()
	if !ok || p.Hash != h || p.File != "twtxt-2025-01-01.txt" {
		t.Errorf("main prev = %+v, want hash %s", p, h)
	}
	if got := PrevURL("https://me.example/feeds/twtxt.txt", p); got != "https://me.example/feeds/twtxt-2025-01-01.txt" {
		t.Errorf("PrevURL = %s", got)
	}
}

// A feed written newest first archives its oldest twts, not its first lines.
func TestRotateNewestFirst(t *testing.T) {
	const hashURL = "https://me.example/twtxt.txt"
	var b strings.Builder
	b.WriteString("# nick = me\n\n")
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 9; i >= 0; i-- {
		b.WriteString(FormatTwtLine(base.Add(time.Duration(i)*time.Hour), fmt.Sprintf("twt %d", i)) + "\n")
	}
	f := LoadFeedFile([]byte(b.String()))
	arc := f.PlanArchive(8, 3, hashURL)
	a := arc.Parse()
	if len(a.Twts) != 7 || a.Twts[0].Text != "twt 0" || a.Twts[6].Text != "twt 6" {
		t.Fatalf("archive twts = %+v", a.Twts)
	}
	f.TrimArchived(arc, hashURL, "twtxt-2025-01-01.txt")
	var kept []string
	for _, tw := range f.Parse().Twts {
		kept = append(kept, tw.Text)
	}
	if strings.Join(kept, ",") != "twt 9,twt 8,twt 7" {
		t.Errorf("main keeps %v", kept)
	}
}

func TestUserAgent(t *testing.T) {
	ua := FollowerUserAgent("1.2.3", "https://example.com/twtxt.txt", "somebody")
	if ua != "twtxter/1.2.3 (+https://example.com/twtxt.txt; @somebody)" {
		t.Errorf("ua = %s", ua)
	}
	info, ok := ParseUserAgent(ua)
	if !ok || info.URL != "https://example.com/twtxt.txt" || info.Nick != "somebody" {
		t.Errorf("parse = %+v", info)
	}
	info, ok = ParseUserAgent("twtxt/0.1.0@abcdefg (~https://example.com/whoFollows?token=randomtoken123; contact=https://example.com/support)")
	if !ok || info.WhoFollow != "https://example.com/whoFollows?token=randomtoken123" || info.Contact != "https://example.com/support" {
		t.Errorf("multi = %+v", info)
	}
	if AnonymousUserAgent("1.2.3") != "twtxter/1.2.3" {
		t.Errorf("anon")
	}
}
