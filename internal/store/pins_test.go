package store

import (
	"errors"
	"testing"
	"time"
)

func TestPins(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const server = "capsule.example:1965"
	if _, _, ok := s.Pin(server); ok {
		t.Fatal("pin before first use")
	}
	year := time.Now().Add(365 * 24 * time.Hour).Truncate(time.Second)
	if err := s.TrustPin(server, "aaaa", year); err != nil {
		t.Fatal(err)
	}
	if fp, until, ok := s.Pin(server); !ok || fp != "aaaa" || !until.Equal(year) {
		t.Fatalf("pin = %q %v %v", fp, until, ok)
	}

	// A feed on that server refuses a new certificate.
	f, _ := s.UpsertFeed("gemini://capsule.example/twtxt.txt", KindFollow, "cap")
	other, _ := s.UpsertFeed("https://elsewhere.example/twtxt.txt", KindFollow, "web")
	_ = s.ChangedPin(server, "bbbb", year)
	_ = s.RecordFetch(f.ID, FetchState{Error: "changed", Failures: 3, NextFetch: time.Now().Add(time.Hour), CertChange: server})
	_ = s.RecordFetch(other.ID, FetchState{Error: "timeout", Failures: 1, NextFetch: time.Now().Add(time.Hour)})
	// A later failure of another kind keeps the alert.
	_ = s.RecordFetch(f.ID, FetchState{Error: "timeout", Failures: 4, NextFetch: time.Now().Add(time.Hour)})
	if f, _ = s.FeedByID(f.ID); f.CertChange != server {
		t.Fatalf("CertChange = %q", f.CertChange)
	}
	pc, err := s.PendingPin(server)
	if err != nil || pc.Trusted != "aaaa" || pc.Pending != "bbbb" || !pc.PendingNotAfter.Equal(year) {
		t.Fatalf("PendingPin = %+v, %v", pc, err)
	}

	// Accepting a fingerprint that is no longer pending fails.
	if err := s.AcceptPin(server, "cccc"); !errors.Is(err, ErrPinMoved) {
		t.Errorf("stale accept: %v", err)
	}
	if err := s.AcceptPin(server, "bbbb"); err != nil {
		t.Fatal(err)
	}
	if fp, _, _ := s.Pin(server); fp != "bbbb" {
		t.Errorf("pin after accept = %q", fp)
	}
	if _, err := s.PendingPin(server); err == nil {
		t.Errorf("still pending after accept")
	}
	f, _ = s.FeedByID(f.ID)
	if f.CertChange != "" || f.Error != "" || f.Failures != 0 || !f.NextFetch.IsZero() {
		t.Errorf("feed not cleared and due: %+v", f)
	}
	if other, _ = s.FeedByID(other.ID); other.Error != "timeout" || other.NextFetch.IsZero() {
		t.Errorf("unrelated feed touched: %+v", other)
	}

	// A successful fetch clears the alert too.
	_ = s.RecordFetch(f.ID, FetchState{CertChange: server, Error: "x"})
	_ = s.RecordFetch(f.ID, FetchState{OK: true})
	if f, _ = s.FeedByID(f.ID); f.CertChange != "" {
		t.Errorf("OK fetch kept the alert")
	}
}

// A database from before pins upgrades in place and keeps its feeds.
func TestPinsMigration(t *testing.T) {
	path := t.TempDir() + "/twtxter.db"
	all := migrations
	migrations = all[:1]
	s, err := Open(path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO feeds(url, kind, nick, error) VALUES ('https://a.example/twtxt.txt', 'follow', 'a', 'boom')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f, err := s.FeedByURL("https://a.example/twtxt.txt")
	if err != nil || f.Nick != "a" || f.Error != "boom" || f.CertChange != "" {
		t.Fatalf("feed after upgrade: %+v, %v", f, err)
	}
	if err := s.TrustPin("x:1965", "aa", time.Now()); err != nil {
		t.Fatal(err)
	}
}
