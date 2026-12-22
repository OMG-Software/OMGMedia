-- Posters and album covers from the internet. The pictures themselves are files
-- in a folder of ours, and never in a library or in here: some may only be kept
-- for so long, which a copy of this database mustn't get around.

-- Whether titles from a library may be sent to the services that have pictures.
-- It's off until an admin says otherwise.
ALTER TABLE libraries ADD COLUMN online_pictures INTEGER NOT NULL DEFAULT 0 CHECK (online_pictures IN (0, 1));

-- What to ask, and what came of it. Things that are called the same, in
-- different libraries too, have one question between them.
CREATE TABLE online_questions (
    id         INTEGER PRIMARY KEY AUTOINCREMENT, -- never used again, as an answer may still be on its way
    kind       TEXT NOT NULL CHECK (kind IN ('album', 'series', 'film')), -- which also says whom to ask
    key        TEXT NOT NULL, -- the same for spellings that make no difference
    artist     TEXT NOT NULL, -- of an album, or else ''
    title      TEXT NOT NULL,
    year       INTEGER NOT NULL, -- 0 if it isn't known, or of a series
    state      TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN (
        'waiting', -- to be asked
        'found',
        'none',    -- nobody has a picture of it
        'unsure',  -- there's something like it, or more than one
        'refused', -- a user said that the picture is wrong, so it isn't asked again by itself
        'failed'   -- something is wrong with the answer
    )),
    hash       TEXT NOT NULL DEFAULT '', -- of the picture, which its file is named after, or ''
    error      TEXT NOT NULL DEFAULT '', -- why it failed, for people
    attempts   INTEGER NOT NULL DEFAULT 0, -- that came to nothing since the last answer
    asked_at   INTEGER NOT NULL DEFAULT 0, -- when it was last answered, in Unix seconds, or 0
    again_at   INTEGER NOT NULL DEFAULT 0, -- when to ask, or ask again; never if it's refused
    UNIQUE (kind, key)
) STRICT;
CREATE INDEX online_questions_in_turn ON online_questions (kind, again_at);

-- What each question is about: a film, or the container of an album or a series.
-- Something that has a picture of its own has none.
CREATE TABLE online_links (
    item_id      INTEGER UNIQUE REFERENCES items (id) ON DELETE CASCADE,
    container_id INTEGER UNIQUE REFERENCES containers (id) ON DELETE CASCADE,
    library_id   INTEGER NOT NULL REFERENCES libraries (id),
    question_id  INTEGER NOT NULL REFERENCES online_questions (id) ON DELETE CASCADE,
    CHECK ((item_id IS NULL) != (container_id IS NULL))
) STRICT;
CREATE INDEX online_links_by_question ON online_links (question_id);
CREATE INDEX online_links_by_library ON online_links (library_id);

-- Which of those pictures an item can be shown with: a film's own, or that of
-- the album that a song is on. Episodes keep a frame of themselves.
CREATE VIEW item_online_pictures AS
    SELECT k.item_id, q.hash FROM online_links k JOIN online_questions q ON q.id = k.question_id
    WHERE k.item_id IS NOT NULL AND q.hash != ''
    UNION ALL
    SELECT ci.item_id, q.hash FROM container_items ci JOIN containers c ON c.id = ci.container_id AND c.kind = 'album'
    JOIN online_links k ON k.container_id = c.id JOIN online_questions q ON q.id = k.question_id
    WHERE q.hash != '';
