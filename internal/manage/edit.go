package manage

import (
	"context"
	"errors"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// What users say about an item is kept in the database, and so are the
// pictures they choose. The files stay as they are, so this works for libraries
// that are read-only too.

// Values returns everything about an item that can be changed, with its file.
func (m *Manager) Values(ctx context.Context, itemID int64) ([]library.Value, store.File, error) {
	f, info, err := m.Store.ItemFile(ctx, itemID)
	if err != nil {
		return nil, f, err
	}
	lib, err := m.Store.Library(ctx, f.LibraryID)
	if err != nil {
		return nil, f, err
	}
	edits, err := m.Store.ItemEdits(ctx, itemID)
	return library.Values(lib.Kind, f, info, edits), f, err
}

// Edit changes what's said about an item. A nil value goes back to what was
// found in the file.
func (m *Manager) Edit(ctx context.Context, itemID int64, changes map[string]*string) error {
	id, err := m.libraryOf(ctx, itemID)
	if err != nil {
		return err
	}
	// A scan that's under way knows about the edits there were at its start.
	err = m.Libraries.Exclusive(ctx, id, func() error {
		ctx := context.WithoutCancel(ctx)
		f, info, err := m.Store.ItemFile(ctx, itemID)
		if err != nil {
			return err
		}
		lib, err := m.Store.Library(ctx, f.LibraryID)
		if err != nil {
			return err
		}
		edits, err := m.Store.ItemEdits(ctx, itemID)
		if err != nil {
			return err
		}
		edits, d, err := library.Edit(lib.Kind, f, info, edits, changes)
		if bad, ok := errors.AsType[*library.FieldError](err); ok {
			text := bad.Error()
			return refuse(Invalid, "T%s.", text[1:]) // "the year must be …"
		}
		if err != nil {
			return err
		}
		return m.Store.SaveEdits(ctx, store.Item{ID: itemID, LibraryID: lib.ID}, edits, d)
	})
	if err == nil {
		m.changed()
	}
	return err
}

// ReadPicture turns what someone sent into a picture for SetPicture.
func (m *Manager) ReadPicture(ctx context.Context, data []byte) ([]byte, error) {
	jpeg, err := m.Artwork.Import(ctx, data)
	if errors.Is(err, artwork.ErrNotPicture) {
		return nil, refuse(Invalid, "That isn't a picture that can be used. Choose a JPEG, PNG, WebP, GIF or BMP file.")
	}
	return jpeg, err
}

// SetPicture chooses an item's picture, or if it's nil, goes back to the one
// that was found.
func (m *Manager) SetPicture(ctx context.Context, itemID int64, jpeg []byte) error {
	i, err := m.Store.Item(ctx, itemID)
	if err != nil {
		return err
	}
	if err = m.Store.SetPicture(ctx, i, jpeg); err == nil {
		m.changed()
	}
	return err
}
