-- The language of the sound that each user chose last, for the next film, or ''
-- if they never did.
ALTER TABLE users ADD COLUMN sound TEXT NOT NULL DEFAULT '';

-- What a device said about itself. All of it may be untrue. An ID that starts
-- with addr: is for one that only fetches things from us, by its address.
ALTER TABLE devices ADD COLUMN name TEXT NOT NULL DEFAULT '';
ALTER TABLE devices ADD COLUMN maker TEXT NOT NULL DEFAULT '';
ALTER TABLE devices ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE devices ADD COLUMN address TEXT NOT NULL DEFAULT ''; -- the last one
ALTER TABLE devices ADD COLUMN agent TEXT NOT NULL DEFAULT ''; -- the last User-Agent
ALTER TABLE devices ADD COLUMN seen_at INTEGER NOT NULL DEFAULT 0; -- Unix seconds

-- What admins chose for it.
ALTER TABLE devices ADD COLUMN label TEXT NOT NULL DEFAULT ''; -- what to call it instead
ALTER TABLE devices ADD COLUMN profile TEXT NOT NULL DEFAULT ''; -- the name of its file, or '' to find one
ALTER TABLE devices ADD COLUMN blocked INTEGER NOT NULL DEFAULT 0 CHECK (blocked IN (0, 1));
