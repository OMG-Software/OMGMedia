package store

import (
	"context"
	"database/sql"
	"errors"
)

// Device is what users have chosen for a device that things can be played on.
type Device struct {
	// Quality names the most to send to it, or is "" if there's no limit.
	Quality string
	// DrawSubtitles means to always draw them onto the picture, as it doesn't
	// show them itself.
	DrawSubtitles bool
}

// Device returns the choices for a device. Those of an unknown one are empty.
func (s *Store) Device(ctx context.Context, id string) (Device, error) {
	var d Device
	err := s.db.QueryRowContext(ctx, `SELECT quality, draw_subtitles FROM devices WHERE id = ?`, id).Scan(&d.Quality, &d.DrawSubtitles)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, nil
	}
	return d, err
}

// SetDevice remembers the choices for a device.
func (s *Store) SetDevice(ctx context.Context, id string, d Device) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO devices (id, quality, draw_subtitles) VALUES (?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET quality = excluded.quality, draw_subtitles = excluded.draw_subtitles`, id, d.Quality, d.DrawSubtitles)
	return err
}
