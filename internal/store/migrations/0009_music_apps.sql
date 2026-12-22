-- Passwords for music apps, which only work at /rest/. An app can prove that it
-- knows one in a way that only someone who has it too can check, so a hash
-- isn't enough. The key that seals them isn't in this database.
CREATE TABLE app_passwords (
    id         INTEGER PRIMARY KEY AUTOINCREMENT, -- never used again, as what it opened may still be running
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT NOT NULL, -- what the user calls it
    hash       BLOB NOT NULL UNIQUE, -- to find it by
    sealed     BLOB NOT NULL, -- the password itself, encrypted
    created_at INTEGER NOT NULL, -- Unix seconds
    used_at    INTEGER NOT NULL DEFAULT 0, -- to within an hour, or 0 if it never was
    used_by    TEXT NOT NULL DEFAULT '' -- what the app called itself
) STRICT;
CREATE INDEX app_passwords_by_user ON app_passwords (user_id);

-- What each user has marked as a favourite.
CREATE TABLE item_stars (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    item_id    INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    starred_at INTEGER NOT NULL, -- Unix seconds
    PRIMARY KEY (user_id, item_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX item_stars_by_item ON item_stars (item_id);

CREATE TABLE container_stars (
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    container_id INTEGER NOT NULL REFERENCES containers (id) ON DELETE CASCADE,
    starred_at   INTEGER NOT NULL, -- Unix seconds
    PRIMARY KEY (user_id, container_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX container_stars_by_container ON container_stars (container_id);

-- How often each user has played something, and when they last did.
ALTER TABLE watch_state ADD COLUMN plays INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watch_state ADD COLUMN played_at INTEGER NOT NULL DEFAULT 0; -- Unix seconds
UPDATE watch_state SET plays = 1, played_at = updated_at WHERE completed = 1;

-- What a user was playing in an app, to carry on with in another.
CREATE TABLE play_queues (
    user_id     INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    current     INTEGER NOT NULL, -- the place that was playing
    position_ms INTEGER NOT NULL, -- how far into it
    changed_at  INTEGER NOT NULL, -- Unix seconds
    changed_by  TEXT NOT NULL -- what the app called itself
) STRICT;
CREATE TABLE play_queue_items (
    user_id INTEGER NOT NULL REFERENCES play_queues (user_id) ON DELETE CASCADE,
    place   INTEGER NOT NULL, -- from 0
    item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, place)
) STRICT, WITHOUT ROWID;
CREATE INDEX play_queue_items_by_item ON play_queue_items (item_id);

-- Apps keep copies of playlists, and look at these to see if one has changed.
ALTER TABLE playlists ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0; -- Unix seconds
ALTER TABLE playlists ADD COLUMN changed_at INTEGER NOT NULL DEFAULT 0;
UPDATE playlists SET created_at = unixepoch(), changed_at = unixepoch();

-- As the file has it, so there can be more than one in it. The index saves
-- reading what's known about every file in order to list them.
ALTER TABLE files ADD COLUMN genre TEXT GENERATED ALWAYS AS (json_extract(info, '$.tags.genre')) VIRTUAL;
CREATE INDEX files_by_genre ON files (item_id, genre) WHERE missing_since IS NULL AND error = '';
