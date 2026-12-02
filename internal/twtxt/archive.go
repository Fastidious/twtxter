package twtxt

import (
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

// Rotate implements own-feed rotation per the Archive Feeds extension.
//
// When the main feed holds more than maxTwts twts, all but the newest keep
// twts (in file order, which is append order for a main feed) move into a new
// archive feed. The archive inherits the main feed's identity fields (nick and
// every url, so hashes stay stable) and its previous "prev" pointer, forming a
// linked list; the main feed's "prev" then points at the new archive, hinting
// the hash of the archive's last twt.
//
// It returns the archive file contents, or nil when no rotation is needed.
func (f *FeedFile) Rotate(maxTwts, keep int, hashURL, archiveName string) *FeedFile {
	if keep < 0 {
		keep = 0
	}
	var twtIdx []int
	for i := range f.Lines {
		if _, ok := f.TwtAt(i); ok {
			twtIdx = append(twtIdx, i)
		}
	}
	if maxTwts <= 0 || len(twtIdx) <= maxTwts || len(twtIdx) <= keep {
		return nil
	}
	move := twtIdx[:len(twtIdx)-keep]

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
	for _, i := range move {
		arc.Lines = append(arc.Lines, f.Lines[i])
	}

	last, _ := f.TwtAt(move[len(move)-1])
	lastHash, _ := Hash(hashURL, last.Created, last.Text)

	moved := make(map[int]bool, len(move))
	for _, i := range move {
		moved[i] = true
	}
	kept := f.Lines[:0:0]
	for i, l := range f.Lines {
		if !moved[i] {
			kept = append(kept, l)
		}
	}
	// Collapse runs of blank lines left behind.
	f.Lines = kept[:0:0]
	for i, l := range kept {
		if l == "" && i > 0 && kept[i-1] == "" {
			continue
		}
		f.Lines = append(f.Lines, l)
	}
	f.SetField("prev", lastHash+" "+archiveName)
	for len(f.Lines) > 0 && strings.TrimSpace(f.Lines[len(f.Lines)-1]) == "" {
		f.Lines = f.Lines[:len(f.Lines)-1]
	}
	return arc
}
