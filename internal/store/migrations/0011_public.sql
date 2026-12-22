-- Libraries that people may see without a login, while guest access is on.
-- That setting is guest_access in server_state, and it's off if it isn't there.
ALTER TABLE libraries ADD COLUMN public INTEGER NOT NULL DEFAULT 0 CHECK (public IN (0, 1));
