package store

import (
	"context"
	"database/sql"
	"time"
)

// Device is a device that has fetched something from us, or that things can be
// played on, with what people have chosen for it.
type Device struct {
	// ID is that of the renderer, such as dlna: and then a UUID. For a device
	// that only fetches things it's addr: and then its address.
	ID string

	// What it says about itself, which may be untrue.
	Name, Maker, Model string
	Address            string // the last one
	Agent              string // the last User-Agent
	Seen               time.Time

	Label   string // what to call it instead, or ""
	Profile string // the ID of the one to use, or "" to find one
	Blocked bool
	// Quality names the most to send to it, or is "" if there's no limit.
	Quality string
	// DrawSubtitles means to always draw them onto the picture, as it doesn't
	// show them itself.
	DrawSubtitles bool
}

// Devices returns every device that we remember.
func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	return query(ctx, s.db, func(r *sql.Rows, d *Device) error {
		var seen int64
		err := r.Scan(&d.ID, &d.Name, &d.Maker, &d.Model, &d.Address, &d.Agent, &seen, &d.Label, &d.Profile, &d.Blocked, &d.Quality, &d.DrawSubtitles)
		if seen > 0 {
			d.Seen = time.Unix(seen, 0)
		}
		return err
	}, `SELECT id, name, maker, model, address, agent, seen_at, label, profile, blocked, quality, draw_subtitles FROM devices ORDER BY id`)
}

// SaveDevice remembers a device, in place of what was known about it.
func (s *Store) SaveDevice(ctx context.Context, d Device) error {
	var seen int64
	if !d.Seen.IsZero() {
		seen = d.Seen.Unix()
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO devices (id, name, maker, model, address, agent, seen_at, label, profile, blocked, quality, draw_subtitles)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.Name, d.Maker, d.Model, d.Address, d.Agent, seen, d.Label, d.Profile, d.Blocked, d.Quality, d.DrawSubtitles)
	return err
}

// ForgetDevice removes a device, and what was chosen for it.
func (s *Store) ForgetDevice(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id)
	return err
}
