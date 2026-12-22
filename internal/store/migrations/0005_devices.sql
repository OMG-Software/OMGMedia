-- What users have chosen for each device that things can be played on.
CREATE TABLE devices (
    id TEXT PRIMARY KEY, -- as in the API, such as dlna: and then a UUID
    quality TEXT NOT NULL DEFAULT '' -- the most to send, such as 720p, or '' for no limit
) STRICT;
