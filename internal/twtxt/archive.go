package twtxt

import (
	"sort"
	"strings"
)

// PrevURL resolves an Archive Feeds "prev" file name against the URL the
// feed was retrieved from (relative to its base directory).
func PrevURL(feedURL string, p Prev) string {
	return ResolveURL(feedURL, p.File)
}

// ArchiveName returns twtxter's archive file name for a rotation date.
func ArchiveName(date string, n int) string {
	if n <= 1 {
		return "twtxt-" + date + ".txt"
	}
	return "twtxt-" + date + "-" + itoa(n) + ".txt"
}

// PlanArchive implements the first half of own-feed rotation per the Archive
// Feeds extension: when the feed holds more than maxTwts twts, it returns an
// archive feed with all but the newest keep of them, oldest first. The twts
// are picked by timestamp, so a feed written newest first archives its old
// twts too. The archive inherits the feed's identity fields (nick and every
// url, so hashes stay stable) and its "prev" pointer, extending the linked
// list of archives.
//
// The feed itself is left as is: TrimArchived removes the archived twts
// once the archive is published. It returns nil when no rotation is needed.
func (f *FeedFile) PlanArchive(maxTwts, keep int, hashURL string) *FeedFile {
	if keep < 0 {
		keep = 0
	}
	type lineTwt struct {
		i int
		t Twt
	}
	var twts []lineTwt
	for i := range f.Lines {
		if t, ok := f.TwtAt(i); ok {
			twts = append(twts, lineTwt{i, t})
		}
	}
	if maxTwts <= 0 || len(twts) <= maxTwts || len(twts) <= keep {
		return nil
	}
	sort.SliceStable(twts, func(a, b int) bool { return twts[a].t.Created.Before(twts[b].t.Created) })
	move := twts[:len(twts)-keep]

	meta := f.Parse().Meta
	arc := &FeedFile{}
	arc.Lines = append(arc.Lines, "# Archived twts of "+hashURL)
	if n := meta.Nick(); n != "" {
		arc.Lines = append(arc.Lines, FormatMetadataLine("nick", n))
	}
	for _, u := range meta.URLs() {
		arc.Lines = append(arc.Lines, FormatMetadataLine("url", u))
	}
	if p := meta.Get("prev"); p != "" {
		arc.Lines = append(arc.Lines, FormatMetadataLine("prev", p))
	}
	arc.Lines = append(arc.Lines, "")
	for _, m := range move {
		arc.Lines = append(arc.Lines, f.Lines[m.i])
	}
	return arc
}

// TrimArchived implements the second half of rotation, once the archive
// (named name, relative to the feed) is published: it removes the twts
// archived in arc from the feed and points the feed's "prev" at the
// archive, hinting the hash of its newest twt. Twts are matched by hash, so
// twts posted, edited or deleted since PlanArchive are handled. It returns
// how many twts it removed.
func (f *FeedFile) TrimArchived(arc *FeedFile, hashURL, name string) int {
	archived := map[string]bool{}
	var newest Twt
	for _, t := range arc.Parse().Twts {
		h, _ := Hash(hashURL, t.Created, t.Text)
		archived[h] = true
		if !t.Created.Before(newest.Created) {
			newest = t
		}
	}
	removed := 0
	kept := f.Lines[:0:0]
	for i, l := range f.Lines {
		if t, ok := f.TwtAt(i); ok {
			if h, _ := Hash(hashURL, t.Created, t.Text); archived[h] {
				removed++
				continue
			}
		}
		kept = append(kept, l)
	}
	// Collapse runs of blank lines left behind.
	f.Lines = kept[:0:0]
	for i, l := range kept {
		if l == "" && i > 0 && kept[i-1] == "" {
			continue
		}
		f.Lines = append(f.Lines, l)
	}
	if len(archived) > 0 {
		lastHash, _ := Hash(hashURL, newest.Created, newest.Text)
		f.SetField("prev", lastHash+" "+name)
	}
	for len(f.Lines) > 0 && strings.TrimSpace(f.Lines[len(f.Lines)-1]) == "" {
		f.Lines = f.Lines[:len(f.Lines)-1]
	}
	return removed
}
