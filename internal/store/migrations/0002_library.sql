-- AUTOINCREMENT on items and containers means an ID is never reused. TVs
-- remember IDs, so a reused one would show them the wrong thing.

CREATE TABLE libraries (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('videos', 'music', 'photos')),
    root         TEXT NOT NULL,
    writable     INTEGER NOT NULL DEFAULT 0 CHECK (writable IN (0, 1)),
    dlna_visible INTEGER NOT NULL CHECK (dlna_visible IN (0, 1)),
    UNIQUE (root, kind)
) STRICT;

-- One playable thing, described by its files' tags and names.
CREATE TABLE items (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    library_id   INTEGER NOT NULL REFERENCES libraries (id),
    kind         TEXT NOT NULL CHECK (kind IN ('video', 'audio', 'photo')),
    title        TEXT NOT NULL,
    sort_title   TEXT NOT NULL,
    artist       TEXT NOT NULL DEFAULT '',
    album_artist TEXT NOT NULL DEFAULT '',
    album        TEXT NOT NULL DEFAULT '',
    disc         INTEGER NOT NULL DEFAULT 0,
    track        INTEGER NOT NULL DEFAULT 0,
    series       TEXT NOT NULL DEFAULT '',
    season       INTEGER, -- 0 is specials
    episode      INTEGER,
    year         INTEGER NOT NULL DEFAULT 0,
    taken        TEXT, -- local time at the camera, 2006-01-02T15:04:05
    duration_ms  INTEGER NOT NULL DEFAULT 0,
    added_at     INTEGER NOT NULL -- Unix seconds
) STRICT;
CREATE INDEX items_by_library ON items (library_id, kind, sort_title, id);

CREATE TABLE files (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    library_id    INTEGER NOT NULL REFERENCES libraries (id),
    item_id       INTEGER REFERENCES items (id), -- NULL if it was never readable
    path          TEXT NOT NULL,    -- relative to the library, with / separators
    size          INTEGER NOT NULL,
    mtime_ns      INTEGER NOT NULL,
    fingerprint   TEXT NOT NULL,
    sidecar       TEXT NOT NULL DEFAULT '', -- artwork file next to it
    info          TEXT,             -- media.Info as JSON
    error         TEXT NOT NULL DEFAULT '', -- why it can't be played
    scan_version  INTEGER NOT NULL, -- of the scanner that read it
    missing_since INTEGER           -- Unix seconds; NULL if present
) STRICT;
-- A missing file keeps its old path, which another file may since have taken.
CREATE UNIQUE INDEX files_by_path ON files (library_id, path) WHERE missing_since IS NULL;
CREATE INDEX files_by_item ON files (item_id);

-- Items with at least one file that can be played right now.
CREATE VIEW visible_items AS
    SELECT * FROM items WHERE EXISTS (
        SELECT 1 FROM files WHERE item_id = items.id AND missing_since IS NULL AND error = ''
    );

CREATE TABLE containers (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    library_id INTEGER NOT NULL REFERENCES libraries (id),
    parent_id  INTEGER REFERENCES containers (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('folder', 'artist', 'album', 'series', 'season', 'year', 'month')),
    key        TEXT NOT NULL, -- identifies it within its library and kind
    title      TEXT NOT NULL,
    position   INTEGER NOT NULL DEFAULT 0, -- order among its siblings, before the title
    UNIQUE (library_id, kind, key)
) STRICT;
CREATE INDEX containers_by_parent ON containers (parent_id);

CREATE TABLE container_items (
    container_id INTEGER NOT NULL REFERENCES containers (id) ON DELETE CASCADE,
    item_id      INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    position     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (container_id, item_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX container_items_by_item ON container_items (item_id);

-- Rows are kept in step with items by the store. The rowid is the item's ID.
CREATE VIRTUAL TABLE items_fts USING fts5 (
    title, artist, album, series,
    tokenize = 'unicode61 remove_diacritics 2', prefix = '2 3'
);
