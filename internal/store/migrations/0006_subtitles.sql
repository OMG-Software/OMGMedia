-- Files with subtitles, beside a film or in a folder for them. A film's own
-- tracks are in files.info.
CREATE TABLE subtitles (
    id INTEGER PRIMARY KEY AUTOINCREMENT, -- never used again, as devices may remember it
    file_id INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    path TEXT NOT NULL, -- relative to the library
    size INTEGER NOT NULL,
    mtime_ns INTEGER NOT NULL,
    codec TEXT NOT NULL,
    language TEXT NOT NULL,
    title TEXT NOT NULL,
    is_default INTEGER NOT NULL,
    forced INTEGER NOT NULL,
    hearing_impaired INTEGER NOT NULL,
    UNIQUE (file_id, path)
) STRICT;

-- The subtitles each user chose last, for the next film: '' if they never did,
-- 'off', or a language, which is 'und' if it wasn't known.
ALTER TABLE users ADD COLUMN subtitles TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN subtitles_hearing_impaired INTEGER NOT NULL DEFAULT 0;

-- Whether subtitles are always drawn onto the picture for a device.
ALTER TABLE devices ADD COLUMN draw_subtitles INTEGER NOT NULL DEFAULT 0;
