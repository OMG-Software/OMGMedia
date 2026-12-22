-- Copies of films, made beforehand for devices that can't play the originals.
-- The copies are in a folder of ours, and never in a library.

-- Which films get one by themselves: none, those that had to be converted when
-- someone played them, or all that common devices can't play.
ALTER TABLE libraries ADD COLUMN prepare TEXT NOT NULL DEFAULT 'played' CHECK (prepare IN ('off', 'played', 'all'));

CREATE TABLE prepared (
    id           INTEGER PRIMARY KEY AUTOINCREMENT, -- never used again, as it's in addresses
    -- NULL once the file has been forgotten. Then the copy goes too, and until it
    -- has gone, this is how we know of it.
    file_id      INTEGER UNIQUE REFERENCES files (id) ON DELETE SET NULL,
    fingerprint  TEXT NOT NULL, -- of the content that it's for
    state        TEXT NOT NULL CHECK (state IN (
        'waiting', -- to be made
        'ready',
        'failed',  -- it can't be made, and isn't tried again by itself
        'deleted'  -- someone didn't want it, so it isn't made again by itself
    )),
    wanted       INTEGER NOT NULL, -- 2 if someone asked for it, 1 if someone played the film, or else 0
    asked_at     INTEGER NOT NULL, -- Unix seconds, as are the others
    attempts     INTEGER NOT NULL DEFAULT 0, -- that didn't end well, counting one that's under way
    error        TEXT NOT NULL DEFAULT '', -- why it can't be made, for people

    -- The rest is about one that's ready.
    folder       TEXT NOT NULL DEFAULT '', -- where it is, as the setting may have changed since
    name         TEXT NOT NULL DEFAULT '',
    size         INTEGER NOT NULL DEFAULT 0,
    info         TEXT, -- media.Info as JSON
    sound        INTEGER NOT NULL DEFAULT -1, -- which track of the film it has, by ffmpeg's number
    picture_kept INTEGER NOT NULL DEFAULT 0 CHECK (picture_kept IN (0, 1)), -- it wasn't converted
    made_at      INTEGER NOT NULL DEFAULT 0,
    played_at    INTEGER NOT NULL DEFAULT 0 -- or 0 if it never was
) STRICT;
CREATE INDEX prepared_by_state ON prepared (state);
