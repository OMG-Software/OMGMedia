-- What users have changed about items. A scan never touches these: they're
-- laid over whatever it finds in the file.
CREATE TABLE metadata_overrides (
    item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    field   TEXT NOT NULL,
    value   TEXT NOT NULL, -- '' means that it's empty on purpose
    PRIMARY KEY (item_id, field)
) STRICT, WITHOUT ROWID;

-- Pictures that users have chosen. Many items can have the same one.
CREATE TABLE pictures (
    hash TEXT PRIMARY KEY,
    data BLOB NOT NULL -- a JPEG of our own making
) STRICT;

CREATE TABLE item_pictures (
    item_id INTEGER PRIMARY KEY REFERENCES items (id) ON DELETE CASCADE,
    hash    TEXT NOT NULL REFERENCES pictures (hash)
) STRICT;
CREATE INDEX item_pictures_by_hash ON item_pictures (hash);

-- Names a file that's put in the library's folder when it's made writable. If
-- that file isn't there, neither is the drive. '' if it never was writable.
ALTER TABLE libraries ADD COLUMN marker TEXT NOT NULL DEFAULT '';

-- Changes to files that are under way. A row is here before the first file
-- moves, and goes in the same transaction as the result is saved in. One that
-- a crash left behind says what has to be put right.
CREATE TABLE changes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    library_id INTEGER NOT NULL REFERENCES libraries (id),
    file_id    INTEGER NOT NULL, -- 0 if it's new
    action     TEXT NOT NULL CHECK (action IN ('move', 'trash', 'restore', 'erase', 'add')),
    moves      TEXT NOT NULL, -- JSON; see encodeMoves
    ref        TEXT NOT NULL, -- the ID of the trash or the upload
    user_name  TEXT NOT NULL
) STRICT;

-- What's in the trash. Its files are in a folder with this ID, and their rows
-- in files are marked as missing.
CREATE TABLE trash (
    id         TEXT PRIMARY KEY,
    library_id INTEGER NOT NULL REFERENCES libraries (id),
    file_id    INTEGER NOT NULL UNIQUE REFERENCES files (id),
    moves      TEXT NOT NULL, -- JSON, from where they were to where they are
    deleted_at INTEGER NOT NULL, -- Unix seconds
    user_name  TEXT NOT NULL -- who put it there
) STRICT;

-- Files that are being sent to us.
CREATE TABLE uploads (
    id          TEXT PRIMARY KEY,
    library_id  INTEGER NOT NULL REFERENCES libraries (id),
    folder      TEXT NOT NULL, -- where it's going, relative to the library
    name        TEXT NOT NULL,
    size        INTEGER NOT NULL, -- when it's complete
    received    INTEGER NOT NULL DEFAULT 0, -- how much is safely on the disk
    checksum    INTEGER NOT NULL DEFAULT 0, -- CRC-32 of that much
    modified_ms INTEGER NOT NULL, -- the file's own date, in Unix milliseconds
    user_name   TEXT NOT NULL, -- who started it
    updated_at  INTEGER NOT NULL -- Unix seconds
) STRICT;

CREATE TABLE playlists (
    id         INTEGER PRIMARY KEY AUTOINCREMENT, -- never used again, as devices may remember it
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    shared     INTEGER NOT NULL DEFAULT 0 CHECK (shared IN (0, 1)) -- with other users, and with devices
) STRICT;
CREATE INDEX playlists_by_user ON playlists (user_id);

-- An item can be in a playlist more than once.
CREATE TABLE playlist_items (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    playlist_id INTEGER NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    item_id     INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    position    INTEGER NOT NULL -- only the order matters, as there can be gaps
) STRICT;
CREATE INDEX playlist_items_in_order ON playlist_items (playlist_id, position);
CREATE INDEX playlist_items_by_item ON playlist_items (item_id);

-- What devices may see of playlists: those that are shared, with something in
-- them that's shared too.
CREATE VIEW shared_playlists AS
    SELECT * FROM playlists WHERE shared = 1 AND EXISTS (
        SELECT 1 FROM playlist_items e JOIN shared_items i ON i.id = e.item_id WHERE e.playlist_id = playlists.id
    );
