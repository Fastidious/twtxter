package store

import (
	"errors"
	"time"
)

// Gemini certificate pins (see fetch.PinStore). Servers are "host:port".

// Pin returns the certificate fingerprint trusted for a Gemini server.
func (s *Store) Pin(server string) (string, time.Time, bool) {
	var fp string
	var notAfter int64
	if err := s.db.QueryRow(`SELECT fingerprint, not_after FROM tls_pins WHERE server = ?`, server).Scan(&fp, &notAfter); err != nil {
		return "", time.Time{}, false
	}
	return fp, time.Unix(notAfter, 0), true
}

// TrustPin trusts fingerprint for server.
func (s *Store) TrustPin(server, fingerprint string, notAfter time.Time) error {
	_, err := s.db.Exec(`INSERT INTO tls_pins(server, fingerprint, not_after, trusted_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(server) DO UPDATE SET
			trusted_at = CASE WHEN fingerprint = excluded.fingerprint THEN trusted_at ELSE excluded.trusted_at END,
			pending = CASE WHEN pending = excluded.fingerprint THEN '' ELSE pending END,
			fingerprint = excluded.fingerprint, not_after = excluded.not_after`,
		server, fingerprint, notAfter.Unix(), time.Now().Unix())
	return err
}

// ChangedPin records the untrusted certificate server presented, for the
// user to review.
func (s *Store) ChangedPin(server, fingerprint string, notAfter time.Time) error {
	_, err := s.db.Exec(`UPDATE tls_pins SET pending = ?, pending_not_after = ? WHERE server = ?`,
		fingerprint, notAfter.Unix(), server)
	return err
}

// PinChange is a Gemini server's trusted certificate and the different one
// it presents now.
type PinChange struct {
	Server          string
	Trusted         string // fingerprint
	TrustedUntil    time.Time
	TrustedSince    time.Time
	Pending         string // fingerprint
	PendingNotAfter time.Time
}

// PendingPin returns server's certificate change, if one awaits review.
func (s *Store) PendingPin(server string) (PinChange, error) {
	pc := PinChange{Server: server}
	var until, since, pendingUntil int64
	err := s.db.QueryRow(`SELECT fingerprint, not_after, trusted_at, pending, pending_not_after FROM tls_pins WHERE server = ?`, server).
		Scan(&pc.Trusted, &until, &since, &pc.Pending, &pendingUntil)
	if err != nil || pc.Pending == "" {
		return pc, ErrNotFound
	}
	pc.TrustedUntil, pc.TrustedSince, pc.PendingNotAfter = time.Unix(until, 0), time.Unix(since, 0), time.Unix(pendingUntil, 0)
	return pc, nil
}

// ErrPinMoved is returned when the certificate being accepted is no longer
// the one the server presents.
var ErrPinMoved = errors.New("the server's certificate changed again; review it once more")

// AcceptPin trusts the certificate the user reviewed (fingerprint, which
// must still be pending for server) and makes the feeds that refused it due
// for a fetch.
func (s *Store) AcceptPin(server, fingerprint string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE tls_pins SET fingerprint = pending, not_after = pending_not_after, trusted_at = ?,
		pending = '', pending_not_after = 0 WHERE server = ? AND pending = ? AND pending != ''`,
		time.Now().Unix(), server, fingerprint)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrPinMoved
	}
	if _, err := tx.Exec(`UPDATE feeds SET cert_change = '', error = '', failures = 0, next_fetch = 0 WHERE cert_change = ?`, server); err != nil {
		return err
	}
	return tx.Commit()
}
